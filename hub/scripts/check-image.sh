#!/usr/bin/env bash
# What must be true of the hub image, whatever else changes. Needs Docker; usage:  hub/scripts/check-image.sh unstick-hub:ci
#   - it runs as the non-root user the chart also sets (65532) and starts the hub with `serve`;
#   - it holds the hub binary and nothing from the test tooling (no unstick-testdb), and no shell or package manager;
#   - it has the CA certificates the hub needs to talk to Apple's push servers;
#   - it is linked to this repository (the registry uses that label to attach the package to it);
#   - an unknown command is refused with the usage text and exit code 2.
set -euo pipefail
image=${1:?usage: check-image.sh IMAGE}

fail() { echo "::error::image check: $*"; exit 1; }

user=$(docker image inspect --format '{{.Config.User}}' "$image")
[ "$user" = "65532:65532" ] || fail "runs as '$user', want 65532:65532"

entry=$(docker image inspect --format '{{json .Config.Entrypoint}} {{json .Config.Cmd}}' "$image")
[ "$entry" = '["/unstick-hub"] ["serve"]' ] || fail "entrypoint/command are $entry"

source_label=$(docker image inspect --format '{{index .Config.Labels "org.opencontainers.image.source"}}' "$image")
[ "$source_label" = "https://github.com/c4po/unstick" ] || fail "source label is '$source_label'"

cid=$(docker create "$image")
files=$(docker export "$cid" | tar -t)
docker rm "$cid" >/dev/null
grep -qx 'unstick-hub' <<<"$files" || fail "the hub binary is not in the image"
if grep -q 'unstick-testdb' <<<"$files"; then fail "the test-schema tool is in the image"; fi
if grep -qE '^(bin|usr/bin|sbin|usr/sbin)/(sh|bash|dash|busybox|apt|apt-get|apk)$' <<<"$files"; then fail "a shell or package manager is in the image"; fi
grep -q '^etc/ssl/certs/ca-certificates.crt$' <<<"$files" || fail "no CA certificates in the image"

set +e
out=$(docker run --rm "$image" definitely-not-a-command 2>&1)
code=$?
set -e
[ "$code" -eq 2 ] || fail "an unknown command exited with $code, want 2"
grep -q 'usage: unstick-hub' <<<"$out" || fail "an unknown command did not print the usage: $out"

echo "image ok: $image ($(docker image inspect --format '{{.Size}}' "$image" | awk '{printf "%.1f MB", $1/1000000}'), user $user)"
