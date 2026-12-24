#!/usr/bin/env bash
# GitHub's hosted macOS arm64 runners are often out of capacity. A job that gets no runner waits about 15 minutes, is then given up
# ("The job was not acquired by Runner of type hosted even after multiple attempts") and ends as cancelled without running a single
# step. That is not a test result. This script re-runs such a job, a few times at most, so the check gets a real chance to run.
#
# It re-runs only when ALL of these hold, so a real failure or a job cancelled by a newer push is never re-run:
#   1. the workflow run has finished and did not succeed;
#   2. a job of its latest attempt ended cancelled/failed with zero steps AND carries the "not acquired by Runner" annotation;
#   3. the run has re-runs left (attempt 1 is the original, so MAX_RERUNS=3 allows attempts 2, 3 and 4);
#   4. it is still the newest run of that workflow for its branch and event (re-running an old run shares the concurrency group
#      of the newer one and could cancel it).
#
# Environment: RUN_ID (required); REPO (owner/name, default $GITHUB_REPOSITORY); MAX_RERUNS (default 3);
#              DRY_RUN=1 decides and prints but does not re-run. Needs the gh CLI (GH_TOKEN in Actions).
# Locally: DRY_RUN=1 REPO=c4po/unstick RUN_ID=<id> scripts/rerun-unacquired-jobs.sh
set -euo pipefail

repo=${REPO:-${GITHUB_REPOSITORY:-}}
run_id=${RUN_ID:-}
max_reruns=${MAX_RERUNS:-3}
dry_run=${DRY_RUN:-0}

# These come from workflow inputs, so they are checked before they go anywhere near a command or a URL.
[[ $repo =~ ^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$ ]] || { echo "::error::REPO must look like owner/name"; exit 2; }
[[ $run_id =~ ^[0-9]+$ ]] || { echo "::error::RUN_ID must be a number"; exit 2; }
[[ $max_reruns =~ ^[0-9]+$ ]] || { echo "::error::MAX_RERUNS must be a number"; exit 2; }

note() {
  echo "$*"
  if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then echo "$*" >> "$GITHUB_STEP_SUMMARY"; fi
}

run=$(gh api "repos/$repo/actions/runs/$run_id")
status=$(jq -r '.status' <<<"$run")
conclusion=$(jq -r '.conclusion // "none"' <<<"$run")
attempt=$(jq -r '.run_attempt' <<<"$run")
workflow_id=$(jq -r '.workflow_id' <<<"$run")
branch=$(jq -r '.head_branch' <<<"$run")
event=$(jq -r '.event' <<<"$run")

if [ "$status" != completed ]; then note "Run $run_id is $status, not finished: nothing to do."; exit 0; fi
if [ "$conclusion" = success ]; then note "Run $run_id succeeded: nothing to do."; exit 0; fi

# 2. jobs that never started, then the ones GitHub says it could not give a runner
candidates=$(gh api "repos/$repo/actions/runs/$run_id/jobs?filter=latest&per_page=100" \
  --jq '.jobs[] | select((.conclusion == "cancelled" or .conclusion == "failure") and (.steps | length) == 0) | "\(.id) \(.name)"')
unacquired=()
while read -r job_id job_name; do
  [ -n "$job_id" ] || continue
  hit=$(gh api "repos/$repo/check-runs/$job_id/annotations" --jq 'any(.[]; (.message // "") | test("not acquired by Runner"))')
  if [ "$hit" = true ]; then unacquired+=("$job_name"); fi
done <<<"$candidates"

if [ "${#unacquired[@]}" -eq 0 ]; then
  note "Run $run_id ($conclusion): no job was left without a runner, so this is a real result. Not re-running."
  exit 0
fi
note "Run $run_id (attempt $attempt): GitHub never gave a runner to: $(printf '%s; ' "${unacquired[@]}")"

# 3. budget
if [ "$attempt" -gt "$max_reruns" ]; then
  note "Giving up: $max_reruns re-runs were already used. Re-run it by hand later: gh run rerun $run_id --failed"
  exit 0
fi

# 4. only the newest run of this workflow on this branch and event
newest=$(gh api --method GET "repos/$repo/actions/workflows/$workflow_id/runs" -f branch="$branch" -f event="$event" -f per_page=1 \
  --jq '.workflow_runs[0].id')
if [ "$newest" != "$run_id" ]; then
  note "A newer run ($newest) exists for this branch, so this one is stale. Not re-running."
  exit 0
fi

if [ "$dry_run" = 1 ]; then
  note "Dry run: would re-run the failed jobs of run $run_id (attempt $attempt of at most $((max_reruns + 1)))."
  exit 0
fi

# The run may need a moment after it finished before GitHub accepts a re-run.
for try in 1 2 3; do
  if gh run rerun "$run_id" --failed --repo "$repo"; then
    note "Re-ran the failed jobs of run $run_id (attempt $((attempt + 1)) of at most $((max_reruns + 1)))."
    exit 0
  fi
  echo "Re-run was refused (try $try of 3); waiting"
  sleep 20
done
echo "::error::GitHub refused to re-run run $run_id"
exit 1
