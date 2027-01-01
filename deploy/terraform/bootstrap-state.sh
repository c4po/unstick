#!/usr/bin/env bash
# Makes the bucket Terraform keeps its state in. Terraform cannot make the bucket its own state lives in, so this is a script, run
# once by you with your own gcloud login:
#
#   gcloud auth login && gcloud auth application-default login
#   deploy/terraform/bootstrap-state.sh [--yes] <project-id> [region]
#
# Run it once for EACH project a Terraform root is applied in (the workload project and the edge project, or the one project of the
# proof of concept): each root keeps its state in a bucket of its own project.
#
# It is safe to run again: an existing bucket is left as it is. It asks before it creates anything; --yes does not ask (the Terraform
# workflow, .github/workflows/terraform.yml, runs it that way).
set -euo pipefail

assume_yes=0
if [ "${1:-}" = "--yes" ] || [ "${1:-}" = "-y" ]; then
  assume_yes=1
  shift
fi
project=${1:?usage: bootstrap-state.sh [--yes] <project-id> [region]}
region=${2:-us-central1}
bucket="${project}-tfstate"

command -v gcloud >/dev/null || { echo "gcloud is not installed (https://cloud.google.com/sdk/docs/install)" >&2; exit 1; }

echo "Project:  $project"
echo "Bucket:   gs://$bucket  ($region, uniform access, public access prevented, versioned, old versions pruned)"
echo "Also:     enables the Storage, Service Usage and Resource Manager APIs in the project (Terraform needs them before it can do anything)"
if [ "$assume_yes" != 1 ]; then
  read -r -p "Go ahead? [y/N] " answer
  [ "$answer" = y ] || [ "$answer" = Y ] || { echo "nothing done"; exit 1; }
fi

gcloud services enable storage.googleapis.com serviceusage.googleapis.com cloudresourcemanager.googleapis.com --project="$project"

if gcloud storage buckets describe "gs://$bucket" --project="$project" >/dev/null 2>&1; then
  echo "gs://$bucket exists: leaving it as it is"
else
  gcloud storage buckets create "gs://$bucket" --project="$project" --location="$region" \
    --uniform-bucket-level-access --public-access-prevention
  gcloud storage buckets update "gs://$bucket" --project="$project" --versioning
  # A state file is small; keep the thirty newest versions of it for recovering from a mistake, delete the rest.
  lifecycle=$(mktemp)
  trap 'rm -f "$lifecycle"' EXIT
  cat >"$lifecycle" <<'JSON'
{"rule": [{"action": {"type": "Delete"}, "condition": {"isLive": false, "numNewerVersions": 30}}]}
JSON
  gcloud storage buckets update "gs://$bucket" --project="$project" --lifecycle-file="$lifecycle"
fi

cat <<NEXT

Next, in the Terraform root of this project (deploy/terraform/gcp for the workload project, deploy/terraform/gcp-edge for the edge):

  terraform init -backend-config="bucket=$bucket"
  terraform plan -out=tfplan      # read it, and show it to whoever reviews your infrastructure

The state will hold the database password in clear text (README, "What is in the state"): only you should have access to this bucket.
NEXT
