#!/usr/bin/env bash
# Runs as root at EVERY boot of the proof-of-concept VM (Compute Engine startup script; vm.tf puts this file in the instance). It can be
# run again by hand:   sudo /usr/local/sbin/unstick-start      (it installs itself there). Safe to repeat: it ends with the same
# three containers however many times it runs.
#
# What it does, in order: keeps a copy of itself, stops the containers, makes a swap file (the machine has 1 GB of memory), installs
# Docker, mounts the data disk, reads the secrets from Secret Manager, and starts Postgres 17, the hub and Caddy (which gets the TLS
# certificate and forwards to the hub). The settings come from the instance's metadata (vm.tf), the secrets from Secret Manager (secrets.tf).
#
# Nothing here is secret. Secrets are written only under /run (memory, gone at shutdown, mode 0700).
set -euo pipefail

MD=http://metadata.google.internal/computeMetadata/v1
DATA=/var/lib/unstick # the data disk is mounted here: the database and the certificates
RUN=/run/unstick
POSTGRES_IMAGE=postgres:17
CADDY_IMAGE=caddy:2

log() { echo "unstick-start: $*"; }
md() { curl -fsS -H 'Metadata-Flavor: Google' "$MD/$1"; }
attr() { md "instance/attributes/$1"; }
attr_opt() { attr "$1" 2>/dev/null || true; } # an attribute that may be absent

# --- 1. a copy of this script, to run by hand
tmp=$(mktemp)
attr startup-script >"$tmp"
install -m 0755 "$tmp" /usr/local/sbin/unstick-start
rm -f "$tmp"

# --- 2. the settings
PROJECT=$(attr unstick-project)
HOST=$(attr unstick-host)
IMAGE=$(attr unstick-hub-image)
SECRET_DB=$(attr unstick-secret-db)
SECRET_TOKEN=$(attr unstick-secret-token)
SECRET_APNS=$(attr unstick-secret-apns)
APNS_KEY_ID=$(attr_opt unstick-apns-key-id)
APNS_TEAM_ID=$(attr_opt unstick-apns-team-id)
APNS_TOPIC=$(attr_opt unstick-apns-topic)
log "hub $IMAGE as https://$HOST"

# --- 3. stop what runs. Docker restarts the containers by itself at boot, before this script gets here, with whatever it had mounted
# from /run (which is empty after a reboot): stop them properly (Postgres shuts down cleanly), and start from nothing.
if command -v docker >/dev/null; then
  docker stop -t 60 caddy hub postgres >/dev/null 2>&1 || true
  docker rm caddy hub postgres >/dev/null 2>&1 || true
fi
rm -rf "$RUN"
umask 077
install -d -m 0700 "$RUN"

# --- 4. swap: 1 GB of memory is enough for the three containers only with a swap file behind it
if [ ! -f /swapfile ]; then
  fallocate -l 2G /swapfile
  chmod 600 /swapfile
  mkswap /swapfile >/dev/null
fi
swapon --show=NAME --noheadings | grep -q '^/swapfile' || swapon /swapfile
grep -q '^/swapfile ' /etc/fstab || echo '/swapfile none swap sw 0 0' >>/etc/fstab

# --- 5. Docker (Debian's own package). Images are pulled through Google's mirror of Docker Hub first (no pull limit for it).
if ! command -v docker >/dev/null; then
  install -d /etc/docker
  cat >/etc/docker/daemon.json <<'JSON'
{"registry-mirrors": ["https://mirror.gcr.io"], "log-driver": "json-file", "log-opts": {"max-size": "10m", "max-file": "3"}}
JSON
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq
  apt-get install -y -qq docker.io
fi
systemctl enable --now docker >/dev/null 2>&1

# --- 6. the data disk: formatted once (never when it already holds a file system), then mounted
dev=/dev/disk/by-id/google-unstick-data
for _ in $(seq 1 30); do
  if [ -b "$dev" ]; then break; fi
  sleep 2
done
[ -b "$dev" ] || { echo "unstick-start: the data disk $dev is not attached" >&2; exit 1; }
blkid "$dev" >/dev/null 2>&1 || mkfs.ext4 -m 0 -F -L unstick-data "$dev" >/dev/null
install -d "$DATA"
mountpoint -q "$DATA" || mount -o discard,defaults "$dev" "$DATA"
grep -q " $DATA " /etc/fstab || echo "LABEL=unstick-data $DATA ext4 discard,defaults,nofail 0 2" >>/etc/fstab
install -d "$DATA/postgres" "$DATA/caddy"

# --- 7. the secrets. The first boot can be faster than the permission to read them spreads: try for a minute.
TOKEN=$(md instance/service-accounts/default/token | sed -n 's/.*"access_token" *: *"\([^"]*\)".*/\1/p')
[ -n "$TOKEN" ] || { echo "unstick-start: no access token from the metadata server" >&2; exit 1; }
secret() { # secret <id>: the latest version's contents (fails when there is no version or no permission)
  curl -fsS -H "Authorization: Bearer $TOKEN" \
    "https://secretmanager.googleapis.com/v1/projects/$PROJECT/secrets/$1/versions/latest:access" |
    sed -n 's/.*"data" *: *"\([^"]*\)".*/\1/p' | base64 -d
}
required_secret() {
  local value
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    if value=$(secret "$1" 2>/dev/null) && [ -n "$value" ]; then
      printf '%s' "$value"
      return 0
    fi
    sleep 6
  done
  echo "unstick-start: cannot read the secret $1" >&2
  return 1
}
DB_PASSWORD=$(required_secret "$SECRET_DB")
REGISTER_TOKEN=$(required_secret "$SECRET_TOKEN")

printf '%s' "$DB_PASSWORD" >"$RUN/db_password"
# The Postgres image drops to its own user (999) before it reads the password file: the file has to be that user's.
chown 999:999 "$RUN/db_password"
chmod 0400 "$RUN/db_password"

{
  echo "PORT=8080"
  echo "HUB_DATABASE_URL=postgres://unstick:${DB_PASSWORD}@postgres:5432/unstick?sslmode=disable"
  echo "HUB_DB_MAX_CONNS=3" # the whole database is 1 GB of memory minus everything else
  echo "HUB_LANG=en"
  echo "HUB_PUBLIC_URL=https://${HOST}"
  echo "HUB_TRUSTED_PROXY_HOPS=1" # Caddy is the one proxy in front of the hub
  # Caddy keeps an idle connection to the hub for 2 minutes: the hub must keep it longer, or Caddy sends a request into a connection
  # the hub has just closed and the client gets a 502 (hub/README.md, "Load balancer").
  echo "HUB_IDLE_TIMEOUT_SEC=150"
  echo "HUB_REGISTRATION=open"
  echo "HUB_REQUIRE_REGISTER_TOKEN=1"
  echo "HUB_REGISTER_TOKEN=${REGISTER_TOKEN}"
} >"$RUN/hub.env"

# Apple push needs the three identifiers (metadata) and the key (Secret Manager: you add the first version after the first apply).
apns_mount=()
if [ -n "$APNS_KEY_ID" ] && [ -n "$APNS_TEAM_ID" ] && [ -n "$APNS_TOPIC" ]; then
  APNS_KEY=$(secret "$SECRET_APNS" 2>/dev/null || true)
  if [ -n "$APNS_KEY" ]; then
    printf '%s\n' "$APNS_KEY" >"$RUN/AuthKey.p8"
    chown 65532:65532 "$RUN/AuthKey.p8" # the hub image runs as this user
    chmod 0400 "$RUN/AuthKey.p8"
    apns_mount=(-v "$RUN/AuthKey.p8:/run/apns/AuthKey.p8:ro")
    printf '%s\n' "APNS_KEY_PATH=/run/apns/AuthKey.p8" "APNS_KEY_ID=$APNS_KEY_ID" "APNS_TEAM_ID=$APNS_TEAM_ID" "APNS_TOPIC=$APNS_TOPIC" >>"$RUN/hub.env"
    log "Apple push: on"
  else
    log "Apple push: OFF, the secret $SECRET_APNS has no version yet (the hub only logs what it would push). Add the key, then run this script again."
  fi
else
  log "Apple push: OFF, no key id, team id and topic were given"
fi

cat >"$RUN/Caddyfile" <<CADDY
${HOST} {
    reverse_proxy hub:8080
}
CADDY

# --- 8. images (a pull can fail for a moment right after boot)
pull() {
  for _ in 1 2 3 4 5; do
    docker pull -q "$1" >/dev/null && return 0
    sleep 10
  done
  echo "unstick-start: cannot pull $1" >&2
  return 1
}
pull "$POSTGRES_IMAGE"
pull "$CADDY_IMAGE"
pull "$IMAGE"

# --- 9. the containers
docker network inspect unstick >/dev/null 2>&1 || docker network create unstick >/dev/null

# Small settings for a machine with 1 GB of memory. The password file is only read when the data directory is made (the first boot).
docker run -d --name postgres --restart unless-stopped --network unstick --shm-size 128m \
  -e POSTGRES_USER=unstick -e POSTGRES_DB=unstick -e POSTGRES_PASSWORD_FILE=/run/secrets/db_password \
  -v "$RUN/db_password:/run/secrets/db_password:ro" -v "$DATA/postgres:/var/lib/postgresql/data" \
  "$POSTGRES_IMAGE" \
  -c shared_buffers=64MB -c max_connections=30 -c work_mem=2MB -c maintenance_work_mem=32MB -c effective_cache_size=256MB >/dev/null

# Over TCP, not the socket: while the first boot builds the database, Postgres answers on the socket only, and is not ready yet.
for _ in $(seq 1 90); do
  docker exec postgres pg_isready -q -h 127.0.0.1 -U unstick -d unstick && break
  sleep 2
done
docker exec postgres pg_isready -q -h 127.0.0.1 -U unstick -d unstick || { echo "unstick-start: Postgres did not come up" >&2; exit 1; }

# The hub applies its database migrations itself when it starts. Port 8080 is only on the Docker network: the outside reaches it through Caddy.
docker run -d --name hub --restart unless-stopped --network unstick \
  --read-only --tmpfs /tmp --cap-drop ALL --security-opt no-new-privileges \
  --env-file "$RUN/hub.env" "${apns_mount[@]}" "$IMAGE" >/dev/null

docker run -d --name caddy --restart unless-stopped --network unstick -p 80:80 -p 443:443 \
  -v "$RUN/Caddyfile:/etc/caddy/Caddyfile:ro" -v "$DATA/caddy:/data" "$CADDY_IMAGE" >/dev/null

docker image prune -f >/dev/null 2>&1 || true

# --- 10. a look, for the serial console and the journal
sleep 10
docker ps --format '{{.Names}}: {{.Status}} ({{.Image}})'
docker logs --tail 5 hub 2>&1 | sed 's/^/hub: /' || true
log "done"
