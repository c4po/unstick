#!/usr/bin/env bash
# unstick-deploy: the ONLY command the CI deploy key may run on the server (an sshd forced command).
#
#   deploy <tag>          run the hub image <tag>            (also what you type by hand to roll back)
#   deploy <tag> files    same, and a tar of compose.yml, Caddyfile and litestream.yml follows on stdin
#
# bootstrap-server.sh installs this file root-owned as /usr/local/sbin/unstick-deploy, so the deploy user cannot edit it.
# Nothing here accepts a path, an image name or a shell fragment from the caller: only a tag that matches a strict pattern.
#
# Flow: validate -> take the lock -> check the new compose file -> pull the image (nothing has changed yet if this fails)
#       -> keep a copy of the old config -> install the new config, switch HUB_TAG -> up -> wait for "healthy"
#       -> on any failure put the previous config and tag back.
set -euo pipefail

APP_DIR="${UNSTICK_DIR:-/opt/unstick}"
WAIT_SECONDS="${UNSTICK_WAIT_SECONDS:-90}"
POLL_SECONDS="${UNSTICK_POLL_SECONDS:-2}"
BUNDLE_FILES=(compose.yml Caddyfile litestream.yml)
REQUIRED_FILES=(hub.env backup.env .env)

log() { printf '[unstick-deploy] %s\n' "$*" >&2; }
die() { log "ERROR: $*"; exit 1; }

# sshd hands the client's command over in SSH_ORIGINAL_COMMAND; run by hand, the same words are the arguments.
requested="${SSH_ORIGINAL_COMMAND:-$*}"
[[ "$requested" =~ ^deploy\ ([A-Za-z0-9][A-Za-z0-9._-]{0,127})(\ files)?$ ]] || die "usage: deploy <tag> [files]"
tag="${BASH_REMATCH[1]}"
with_files="${BASH_REMATCH[2]:+yes}"

[ -d "$APP_DIR" ] || die "$APP_DIR does not exist (run bootstrap-server.sh first)"
cd "$APP_DIR"
for f in "${REQUIRED_FILES[@]}"; do
  [ -f "$f" ] || die "$APP_DIR/$f is missing; create it from the matching deploy/*.example file (see deploy/README.md)"
done

# One deploy at a time. mkdir is atomic; a lock left behind by a crashed deploy is recognised by its dead pid.
lock="$APP_DIR/.deploy.lock"
if ! mkdir "$lock" 2>/dev/null; then
  holder="$(cat "$lock/pid" 2>/dev/null || true)"
  if [ -n "$holder" ] && kill -0 "$holder" 2>/dev/null; then
    die "another deploy is running (pid $holder)"
  fi
  log "removing a stale lock"
  rm -rf "$lock"
  mkdir "$lock" || die "cannot take the deploy lock"
fi
echo "$$" > "$lock/pid"
incoming="$(mktemp -d "$APP_DIR/.incoming.XXXXXX")"
trap 'rm -rf "$lock" "$incoming"' EXIT

dc() { docker compose --project-directory "$APP_DIR" --file "$APP_DIR/compose.yml" "$@"; }

set_tag() {
  local new
  new="$(mktemp "$APP_DIR/.env.XXXXXX")"
  { grep -v '^HUB_TAG=' "$APP_DIR/.env" || true; echo "HUB_TAG=$1"; } > "$new"
  chmod 600 "$new"
  mv "$new" "$APP_DIR/.env"
}

wait_healthy() {
  local deadline=$((SECONDS + WAIT_SECONDS)) cid status
  while [ "$SECONDS" -lt "$deadline" ]; do
    cid="$(dc ps -q hub 2>/dev/null || true)"
    if [ -n "$cid" ]; then
      status="$(docker inspect --format '{{.State.Health.Status}}' "$cid" 2>/dev/null || true)"
      [ "$status" = healthy ] && return 0
    fi
    sleep "$POLL_SECONDS"
  done
  return 1
}

previous="$(sed -n 's/^HUB_TAG=//p' "$APP_DIR/.env" | tail -n 1)"

# 1. The new config bundle: only the three named files are taken from the archive, each must be a small regular file.
if [ -n "$with_files" ]; then
  tar -xf - -C "$incoming" --no-same-owner --no-same-permissions -- "${BUNDLE_FILES[@]}" 2>/dev/null \
    || die "the config bundle is missing one of: ${BUNDLE_FILES[*]}"
  for f in "${BUNDLE_FILES[@]}"; do
    if [ ! -f "$incoming/$f" ] || [ -L "$incoming/$f" ]; then die "$f in the bundle is not a regular file"; fi
    [ "$(wc -c < "$incoming/$f")" -le 65536 ] || die "$f in the bundle is larger than 64 KiB"
  done
  docker compose --project-directory "$APP_DIR" --file "$incoming/compose.yml" config --quiet \
    || die "the new compose.yml does not validate"
fi

# 2. Fetch before touching anything: a typo in the tag or a registry outage leaves the running system alone.
log "pulling images for tag $tag"
HUB_TAG="$tag" dc pull --quiet || die "could not pull the images for tag $tag; nothing was changed"

# 3. Keep what is running now so a failed deploy can put it back.
mkdir -p "$APP_DIR/.previous"
for f in "${BUNDLE_FILES[@]}"; do
  if [ -f "$APP_DIR/$f" ]; then cp -p "$APP_DIR/$f" "$APP_DIR/.previous/$f"; fi
done

if [ -n "$with_files" ]; then
  for f in "${BUNDLE_FILES[@]}"; do
    install -m 0644 "$incoming/$f" "$APP_DIR/$f"
  done
fi
set_tag "$tag"

rollback() {
  if [ -z "$previous" ] || [ "$previous" = "$tag" ]; then
    log "there is no earlier version to roll back to"
    return 1
  fi
  log "rolling back to $previous"
  for f in "${BUNDLE_FILES[@]}"; do
    if [ -f "$APP_DIR/.previous/$f" ]; then cp -p "$APP_DIR/.previous/$f" "$APP_DIR/$f"; fi
  done
  set_tag "$previous"
  dc up -d --remove-orphans && wait_healthy
}

log "starting $tag"
if dc up -d --remove-orphans && wait_healthy; then
  if [ -n "$previous" ] && [ "$previous" != "$tag" ]; then echo "$previous" > "$APP_DIR/.previous-tag"; fi
  docker image prune --all --force --filter 'until=720h' > /dev/null 2>&1 || true
  log "deployed $tag"
  exit 0
fi

log "the hub did not become healthy with $tag; last log lines:"
dc logs --no-color --tail 30 hub >&2 || true
if rollback; then
  log "rolled back to $previous (the failed deploy is NOT live)"
else
  log "the service may be down: check 'docker compose logs hub' on the server"
  log "if it says the database schema is newer than this version, restore the backup instead (deploy/README.md)"
fi
exit 1
