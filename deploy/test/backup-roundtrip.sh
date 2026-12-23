#!/usr/bin/env bash
# Backup and restore round trip with the real containers (needs Docker; CI runs it):
#   deploy/test/backup-roundtrip.sh <hub-image>
# Runs the hub with Litestream replicating to a local directory (same Litestream version as deploy/compose.yml, a file replica
# instead of a bucket), creates an account and an ask, stops everything, restores into an empty volume, starts a second hub on
# it and checks that the account and the ask are still there. This is the disaster-recovery path in miniature.
set -euo pipefail

image="${1:?usage: backup-roundtrip.sh <hub-image>}"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
litestream="$(sed -n 's|^ *image: \(litestream/litestream:[^ ]*\)$|\1|p' "$here/../compose.yml" | head -n 1)"
[ -n "$litestream" ] || { echo "cannot find the Litestream image in deploy/compose.yml" >&2; exit 1; }

run="rt$$"
vol_a="$run-data-a"; vol_b="$run-data-b"; vol_replica="$run-replica"
work="$(mktemp -d)"
cleanup() {
  docker rm -f "$run-hub-a" "$run-litestream" "$run-hub-b" >/dev/null 2>&1 || true
  docker volume rm "$vol_a" "$vol_b" "$vol_replica" >/dev/null 2>&1 || true
}
trap cleanup EXIT

cat > "$work/litestream.yml" <<'YAML'
dbs:
  - path: /data/hub.db
    replicas:
      - type: file
        path: /replica
        sync-interval: 1s
YAML

wait_for_hub() { # wait_for_hub <port>
  for _ in $(seq 1 40); do
    curl -fsS "http://127.0.0.1:$1/healthz" >/dev/null 2>&1 && return 0
    sleep 0.5
  done
  echo "hub on port $1 did not become healthy" >&2
  return 1
}

echo "== start hub A and Litestream"
docker volume create "$vol_a" >/dev/null
docker volume create "$vol_b" >/dev/null
docker volume create "$vol_replica" >/dev/null
docker run --detach --name "$run-hub-a" --publish 18081:8080 --volume "$vol_a:/data" "$image" >/dev/null
wait_for_hub 18081
docker run --detach --name "$run-litestream" --volume "$vol_a:/data" --volume "$vol_replica:/replica" \
  --volume "$work/litestream.yml:/etc/litestream.yml:ro" "$litestream" replicate -config /etc/litestream.yml >/dev/null

echo "== write data through the API"
reg="$(curl -fsS -X POST http://127.0.0.1:18081/v1/register -H 'content-type: application/json' -d '{"device_name":"roundtrip"}')"
read -r hub_id credential secret < <(printf '%s' "$reg" | python3 -c 'import sys, json; d = json.load(sys.stdin); print(d["hub_id"], d["device"]["credential"], d["agent_key"]["secret"])')
agent="Basic $(printf '%s:%s' "$hub_id" "$secret" | base64 | tr -d '\n')"
ask="$(curl -fsS -X POST http://127.0.0.1:18081/v1/asks -H "authorization: $agent" -H 'content-type: application/json' \
  -d '{"type":"approval","title":"survives a restore","action":{"kind":"bash","command":"true"}}')"
ask_id="$(printf '%s' "$ask" | python3 -c 'import sys, json; print(json.load(sys.stdin)["id"])')"

echo "== wait until Litestream has shipped it"
shipped=""
for _ in $(seq 1 30); do
  if docker run --rm --entrypoint sh --volume "$vol_replica:/replica" "$litestream" -c 'find /replica -name "*.snapshot.lz4" | grep -q . && find /replica -name "*.wal.lz4" | grep -q .'; then
    shipped=yes
    break
  fi
  sleep 1
done
[ -n "$shipped" ] || { echo "nothing was replicated" >&2; docker logs "$run-litestream" >&2; exit 1; }
sleep 4 # sync-interval is 1 s; this leaves room for the last write to be shipped

echo "== stop everything, restore into an EMPTY volume"
docker stop "$run-litestream" "$run-hub-a" >/dev/null
docker run --rm --volume "$vol_b:/data" --volume "$vol_replica:/replica" --volume "$work/litestream.yml:/etc/litestream.yml:ro" \
  "$litestream" restore -config /etc/litestream.yml /data/hub.db

echo "== start hub B on the restored volume and look for the data"
docker run --detach --name "$run-hub-b" --publish 18082:8080 --volume "$vol_b:/data" "$image" >/dev/null
wait_for_hub 18082
code="$(curl -sS -o /dev/null -w '%{http_code}' http://127.0.0.1:18082/v1/me -H "authorization: Bearer $credential")"
[ "$code" = 200 ] || { echo "the restored hub does not know the device credential (HTTP $code)" >&2; exit 1; }
title="$(curl -fsS "http://127.0.0.1:18082/v1/asks/$ask_id" -H "authorization: $agent" | python3 -c 'import sys, json; print(json.load(sys.stdin)["title"])')"
[ "$title" = "survives a restore" ] || { echo "the restored hub returned the wrong ask: $title" >&2; exit 1; }
echo "restore round trip OK (account and ask survived)"
