#!/usr/bin/env bash
# Tests for deploy/deploy.sh with a fake `docker`, so they need no container runtime:  deploy/test/run.sh
# KEEP_TMP=1 leaves the scratch directory in place (the path is printed).
set -uo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
script="${DEPLOY_SCRIPT:-$here/../deploy.sh}"
work="$(mktemp -d)"
if [ -z "${KEEP_TMP:-}" ]; then trap 'rm -rf "$work"' EXIT; else echo "scratch: $work"; fi

pass=0
fail=0
ok() { pass=$((pass + 1)); printf 'ok    %s\n' "$1"; }
bad() { fail=$((fail + 1)); printf 'FAIL  %s\n' "$1"; }
check() { # check <name> <command...>: the command must succeed
  local name="$1"; shift
  if "$@" >/dev/null 2>&1; then ok "$name"; else bad "$name"; fi
}
check_not() { # check_not <name> <command...>: the command must fail
  local name="$1"; shift
  if "$@" >/dev/null 2>&1; then bad "$name"; else ok "$name"; fi
}

# ---- a fake docker: logs every call, can be told which tags fail to pull / start / become healthy ----
mkdir -p "$work/bin"
cat > "$work/bin/docker" <<'FAKE'
#!/usr/bin/env bash
echo "docker $*" >> "$FAKE_LOG"
current_tag() { [ -n "${HUB_TAG:-}" ] && { echo "$HUB_TAG"; return; }; sed -n 's/^HUB_TAG=//p' "$UNSTICK_DIR/.env" | tail -n 1; }
in_list() { case " $1 " in *" $2 "*) return 0 ;; esac; return 1; }
case "$1" in
  compose)
    shift
    while [ "$#" -gt 0 ]; do case "$1" in --project-directory | --file) shift 2 ;; -*) shift ;; *) break ;; esac; done
    case "$1" in
      config) [ -z "${FAKE_CONFIG_FAIL:-}" ] ;;
      pull) ! in_list "${FAKE_PULL_FAIL_TAGS:-}" "$(current_tag)" ;;
      up) ! in_list "${FAKE_UP_FAIL_TAGS:-}" "$(current_tag)" ;;
      ps) echo fakecid ;;
      logs) echo "fake hub log line" ;;
    esac ;;
  inspect) if in_list "${FAKE_UNHEALTHY_TAGS:-}" "$(current_tag)"; then echo unhealthy; else echo healthy; fi ;;
  image) ;;
esac
FAKE
chmod +x "$work/bin/docker"

export PATH="$work/bin:$PATH"
export UNSTICK_WAIT_SECONDS=1 UNSTICK_POLL_SECONDS=0.1
export FAKE_LOG="$work/docker.log"

new_app() { # new_app <name>: a fresh /opt/unstick stand-in with the three secret files
  export UNSTICK_DIR="$work/$1"
  mkdir -p "$UNSTICK_DIR"
  : > "$FAKE_LOG"
  echo "x=1" > "$UNSTICK_DIR/hub.env"
  echo "x=1" > "$UNSTICK_DIR/backup.env"
  echo "HUB_DOMAIN=hub.example.com" > "$UNSTICK_DIR/.env"
  unset FAKE_CONFIG_FAIL FAKE_PULL_FAIL_TAGS FAKE_UP_FAIL_TAGS FAKE_UNHEALTHY_TAGS SSH_ORIGINAL_COMMAND
}
bundle() { # bundle <out.tar> <marker>: a config bundle whose compose.yml says <marker>
  local d
  d="$(mktemp -d "$work/b.XXXXXX")"
  printf 'services: {}\n# %s\n' "$2" > "$d/compose.yml"
  echo "{\$HUB_DOMAIN} {}" > "$d/Caddyfile"
  echo "dbs: []" > "$d/litestream.yml"
  tar -C "$d" -cf "$1" compose.yml Caddyfile litestream.yml
}
deploy() { bash "$script" "$@"; } # arguments form of the command; stdin is whatever the caller redirects
tag_now() { sed -n 's/^HUB_TAG=//p' "$UNSTICK_DIR/.env" | tail -n 1; }
docker_calls() { wc -l < "$FAKE_LOG" | tr -d ' '; }

echo "== command validation"
new_app validate
# shellcheck disable=SC2016  # '$(id)' must reach the script as literal text
for cmd in "" "deploy" "status" "deploy ../x" "deploy a b c" "deploy a;id" 'deploy $(id)' "deploy -x" "deploy .x" "deploy tag files extra" "deploy $(printf 'a%.0s' $(seq 1 129))"; do
  # shellcheck disable=SC2086  # the point is to pass the words exactly as sshd would hand them over
  check_not "rejects: ${cmd:0:40}" deploy $cmd < /dev/null
done
export SSH_ORIGINAL_COMMAND=$'deploy ok\nid'
check_not "rejects a command with a newline" deploy < /dev/null
unset SSH_ORIGINAL_COMMAND
check "nothing was run for any rejected command" test "$(docker_calls)" = 0

echo "== preconditions"
new_app noenv
mv "$UNSTICK_DIR/hub.env" "$UNSTICK_DIR/hub.env.gone"
check_not "refuses without hub.env" deploy deploy t1 < /dev/null
check "and ran nothing" test "$(docker_calls)" = 0

echo "== first deploy with a config bundle"
new_app happy
bundle "$work/b1.tar" first
check "deploy succeeds" deploy deploy sha-1 files < "$work/b1.tar"
check "tag recorded in .env" test "$(tag_now)" = sha-1
check "the existing .env values are kept" grep -q '^HUB_DOMAIN=hub.example.com$' "$UNSTICK_DIR/.env"
check ".env stays private" test "$(stat -c %a "$UNSTICK_DIR/.env" 2>/dev/null || stat -f %Lp "$UNSTICK_DIR/.env")" = 600
check "compose.yml installed" grep -q '# first' "$UNSTICK_DIR/compose.yml"
check "image pulled before up" awk '/ pull /{ if (!p) p = NR } / up /{ if (!u) u = NR } END { exit !(p && u && p < u) }' "$FAKE_LOG"
check "lock released" test ! -e "$UNSTICK_DIR/.deploy.lock"
check "no leftover incoming dir" bash -c "! ls -d '$UNSTICK_DIR'/.incoming.* 2>/dev/null"

echo "== second deploy, sshd-style invocation, no bundle"
export SSH_ORIGINAL_COMMAND="deploy sha-2"
check "deploy succeeds" deploy < /dev/null
unset SSH_ORIGINAL_COMMAND
check "tag switched" test "$(tag_now)" = sha-2
check "previous tag remembered" test "$(cat "$UNSTICK_DIR/.previous-tag")" = sha-1
check "compose.yml untouched without a bundle" grep -q '# first' "$UNSTICK_DIR/compose.yml"

echo "== a bad release rolls back, config included"
bundle "$work/b3.tar" third
export FAKE_UNHEALTHY_TAGS="sha-3"
check_not "deploy of an unhealthy tag fails" deploy deploy sha-3 files < "$work/b3.tar"
check "tag back to sha-2" test "$(tag_now)" = sha-2
check "old compose.yml put back" grep -q '# first' "$UNSTICK_DIR/compose.yml"
check "lock released after a failure" test ! -e "$UNSTICK_DIR/.deploy.lock"

echo "== a release that fails to start rolls back too"
export FAKE_UP_FAIL_TAGS="sha-4"
check_not "deploy fails" deploy deploy sha-4 < /dev/null
check "tag back to sha-2" test "$(tag_now)" = sha-2

echo "== a failed pull changes nothing"
bundle "$work/b5.tar" fifth
export FAKE_PULL_FAIL_TAGS="sha-5"
check_not "deploy fails" deploy deploy sha-5 files < "$work/b5.tar"
check "tag unchanged" test "$(tag_now)" = sha-2
check "compose.yml unchanged" grep -q '# first' "$UNSTICK_DIR/compose.yml"

echo "== the first deploy has nothing to roll back to"
new_app firstbad
export FAKE_UNHEALTHY_TAGS="sha-1"
check_not "deploy fails" deploy deploy sha-1 < /dev/null

echo "== bundle checks"
new_app bundles
d="$(mktemp -d "$work/b.XXXXXX")"
echo "services: {}" > "$d/compose.yml"; echo "{}" > "$d/Caddyfile"
tar -C "$d" -cf "$work/missing.tar" compose.yml Caddyfile
check_not "a bundle missing litestream.yml is refused" deploy deploy t1 files < "$work/missing.tar"
echo "dbs: []" > "$d/litestream.yml"
echo "#!/bin/sh" > "$d/evil.sh"
tar -C "$d" -cf "$work/extra.tar" compose.yml Caddyfile litestream.yml evil.sh
check "an extra member in the bundle is ignored" deploy deploy t2 files < "$work/extra.tar"
check "and not installed" test ! -e "$UNSTICK_DIR/evil.sh"
new_app symlink
d2="$(mktemp -d "$work/b.XXXXXX")"
ln -s /etc/passwd "$d2/compose.yml"; echo "{}" > "$d2/Caddyfile"; echo "dbs: []" > "$d2/litestream.yml"
tar -C "$d2" -cf "$work/symlink.tar" compose.yml Caddyfile litestream.yml
check_not "a symlink in the bundle is refused" deploy deploy t3 files < "$work/symlink.tar"
check "and nothing was installed" test ! -e "$UNSTICK_DIR/compose.yml"
new_app badcompose
bundle "$work/bc.tar" invalid
export FAKE_CONFIG_FAIL=1
check_not "a compose.yml that does not validate is refused" deploy deploy t4 files < "$work/bc.tar"
check "and nothing was installed" test ! -e "$UNSTICK_DIR/compose.yml"

echo "== locking"
new_app lock
mkdir "$UNSTICK_DIR/.deploy.lock"
echo "$$" > "$UNSTICK_DIR/.deploy.lock/pid"
check_not "a live lock blocks a second deploy" deploy deploy t5 < /dev/null
echo 999999 > "$UNSTICK_DIR/.deploy.lock/pid"
check "a stale lock (dead pid) is taken over" deploy deploy t5 < /dev/null

echo
echo "$pass passed, $fail failed"
[ "$fail" = 0 ]
