#!/usr/bin/env bash
# Static checks of the Helm chart; no cluster and no Docker needed:
#   1. helm lint (strict) and helm template for the base chart, each cloud overlay and a file that turns on every option;
#   2. every rendered manifest validated against the Kubernetes schemas (and the Gateway API's), so a typo in a field name is caught;
#   3. the guard rails refuse what they must (no image version, no database, open sign-up, half-set Apple push, ...);
#   4. a few properties the design depends on (grace period, budget, hardening, no Secret objects).
# Tools: helm, and Go for kubeconform. Locally without installing them:
#   HELM="go run helm.sh/helm/v3/cmd/helm@v3.22.1" deploy/helm/test/render-test.sh
set -euo pipefail
cd "$(git rev-parse --show-toplevel)/deploy/helm"

chart=unstick
read -ra helm <<<"${HELM:-helm}"
kv=(--kube-version 1.32.0) # without a cluster helm assumes Kubernetes 1.20, which the chart (kubeVersion) refuses
read -ra kubeconform <<<"${KUBECONFORM:-go run github.com/yannh/kubeconform/cmd/kubeconform@v0.7.0}"
out=$(mktemp -d)
echo "rendered manifests go to $out"

fail() { echo "::error::$*"; exit 1; }

# --- 1. lint and render
declare -A sets=(
  [base]="-f $chart/ci/render.yaml"
  [gcp]="-f $chart/values-gcp.yaml -f $chart/ci/render.yaml"
  [gcp-user]="-f $chart/values-gcp.yaml -f $chart/ci/render.yaml -f $chart/ci/user-extra.yaml"
  [aws]="-f $chart/values-aws.yaml -f $chart/ci/render.yaml"
  [all-options]="-f $chart/ci/render-all-options.yaml"
)
for name in "${!sets[@]}"; do
  # shellcheck disable=SC2086  # the value is a list of helm flags on purpose
  "${helm[@]}" lint "$chart" "${kv[@]}" --strict ${sets[$name]} >/dev/null || fail "helm lint failed for $name"
  # shellcheck disable=SC2086
  "${helm[@]}" template unstick "$chart" "${kv[@]}" --namespace unstick ${sets[$name]} >"$out/$name.yaml" || fail "helm template failed for $name"
  echo "ok - lint and render: $name"
done

# --- 2. schemas. The GKE-specific kinds have no published schema: they are skipped here and only a real cluster can check them.
"${kubeconform[@]}" -strict -summary -kubernetes-version 1.32.0 \
  -schema-location default \
  -schema-location 'https://raw.githubusercontent.com/datreeio/CRDs-catalog/main/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json' \
  -skip GCPBackendPolicy,HealthCheckPolicy \
  "$out"/*.yaml || fail "a rendered manifest does not match the Kubernetes schemas"
echo "ok - schemas"

# --- 3. what must be refused
expect_fail() { # expect_fail <text the error must contain> <helm flags...>
  local want=$1 msg
  shift
  if msg=$("${helm[@]}" template unstick "$chart" "${kv[@]}" "$@" 2>&1); then fail "rendering should have failed ($want): $*"; fi
  grep -q -- "$want" <<<"$msg" || fail "rendering failed, but not with '$want': $msg"
  echo "ok - refused: $want"
}
base=(-f "$chart/ci/render.yaml")
expect_fail "image.tag" "${base[@]}" --set image.tag=
expect_fail "database.existingSecret" "${base[@]}" --set database.existingSecret=
expect_fail "sign-up would be open" "${base[@]}" --set registerToken.existingSecret=
expect_fail "apns.existingSecret" "${base[@]}" --set apns.existingSecret=
expect_fail "apns.keyId" "${base[@]}" --set apns.keyId=
expect_fail "ingress.host" "${base[@]}" --set ingress.enabled=true
expect_fail "httpRoute.parentRefs" "${base[@]}" --set httpRoute.enabled=true
expect_fail "registration" "${base[@]}" --set hub.registration=maybe # the values schema
expect_fail "digest" "${base[@]}" --set image.digest=latest # the values schema
expect_fail "latest" "${base[@]}" --set image.tag=latest
expect_fail "not both" "${base[@]}" --set image.digest=sha256:0000000000000000000000000000000000000000000000000000000000000000
# these must NOT be refused
"${helm[@]}" template unstick "$chart" "${kv[@]}" "${base[@]}" --set registerToken.existingSecret= --set hub.registration=closed >/dev/null || fail "closed sign-up needs no invitation code"
"${helm[@]}" template unstick "$chart" "${kv[@]}" "${base[@]}" --set registerToken.existingSecret= --set hub.allowOpenSignup=true >/dev/null || fail "allowOpenSignup should be accepted"
"${helm[@]}" template unstick "$chart" "${kv[@]}" "${base[@]}" --set apns.enabled=false --set apns.existingSecret= >/dev/null || fail "a hub without Apple push should render"
echo "ok - accepted: closed sign-up, allowOpenSignup, no Apple push"

# --- 4. properties
has() { grep -q -- "$2" "$out/$1.yaml" || fail "$1: expected '$2'"; }
has_after() { grep -A1 -- "$2" "$out/$1.yaml" | grep -q -- "$3" || fail "$1: expected '$3' right after '$2'"; } # the value of an env var
count() { local n; n=$(grep -c -- "$2" "$out/$1.yaml" || true); [ "$n" = "$3" ] || fail "$1: expected $3 x '$2', found $n"; }
lacks() { if grep -q -- "$2" "$out/$1.yaml"; then fail "$1: unexpected '$2'"; fi; }
for name in "${!sets[@]}"; do
  lacks "$name" '^kind: Secret$' # the chart only names Secrets that exist; it never holds a secret value
  has "$name" 'readOnlyRootFilesystem: true'
  has "$name" 'allowPrivilegeEscalation: false'
  has "$name" 'type: RuntimeDefault'
  has "$name" 'runAsNonRoot: true'
  has "$name" '"helm.sh/hook": pre-install,pre-upgrade'
  has_after "$name" 'name: HUB_AUTO_MIGRATE' 'value: "0"' # the pods never migrate on their own
  has "$name" 'path: /readyz'
  has "$name" 'path: /healthz'
done
has base 'terminationGracePeriodSeconds: 50' # HUB_DRAIN_SEC 10 + 40
has base 'kind: PodDisruptionBudget'
has base 'kind: NetworkPolicy'
has base 'replicas: 2'
has base 'maxUnavailable: 0'
has gcp 'kind: HTTPRoute'
has gcp 'timeoutSec: 65' # longer than the 50 s long-poll
has_after gcp 'name: HUB_TRUSTED_PROXY_HOPS' 'value: "2"'
has_after gcp 'name: HUB_IDLE_TIMEOUT_SEC' 'value: "620"' # the load balancer reuses its backend connections for 600 s
has gcp 'terminationGracePeriodSeconds: 65' # HUB_DRAIN_SEC 25 + 40
has gcp 'memory: 192Mi'
has_after base 'name: HUB_IDLE_TIMEOUT_SEC' 'value: "65"'
has aws 'kind: Ingress'
has aws 'idle_timeout.timeout_seconds=60' # below the hub's keep-alive (65 s), above its 50 s long-poll
has_after aws 'name: HUB_IDLE_TIMEOUT_SEC' 'value: "65"'
# the cloud overlay's objects survive a values file of the user's that sets extraObjects
has gcp-user 'kind: Gateway'
has gcp-user 'kind: GCPBackendPolicy'
has gcp-user 'name: site-extra'
lacks gcp 'name: site-extra'
# a numeric value in hub.env must not turn into 1e+06
has_after all-options 'name: HUB_MAX_TTL' 'value: "1000000"'
# the migration job follows the same scheduling rules as the pods
count all-options 'example.com/pool: hub' 2
count all-options 'key: example.com/dedicated' 2
count all-options 'priorityClassName: system-cluster-critical' 2
count all-options 'example.com/migrate: "yes"' 1
has all-options 'kind: HorizontalPodAutoscaler'
has all-options '@sha256:'
has all-options 'kind: HTTPRoute'
has all-options 'kind: Ingress'
has all-options 'extra-as-a-map'
lacks all-options 'replicas:' # the autoscaler owns the replica count
# the Gateway the HTTPRoute points at is named after the release, whatever the release is called
"${helm[@]}" template prod "$chart" "${kv[@]}" --namespace unstick -f "$chart/values-gcp.yaml" -f "$chart/ci/render.yaml" >"$out/gcp-prod.yaml"
has gcp-prod 'name: prod-unstick'
awk '/^kind: HTTPRoute/{r=1} r&&/parentRefs:/{p=1} p&&/name:/{print $NF; exit}' "$out/gcp-prod.yaml" | tr -d "'" | grep -qx 'prod-unstick' || fail "gcp-prod: the HTTPRoute does not point at the release's Gateway"
awk '/^kind: Gateway/{g=1} g&&/^metadata:/{m=1} m&&/name:/{print $NF; exit}' "$out/gcp-prod.yaml" | grep -qx 'prod-unstick' || fail "gcp-prod: the Gateway is not named after the release"
# the invitation code must not be empty when sign-up is open; a closed or explicitly open hub does not need the switch
has_after base 'name: HUB_REQUIRE_REGISTER_TOKEN' 'value: "1"'
"${helm[@]}" template unstick "$chart" "${kv[@]}" "${base[@]}" --set hub.registration=closed >"$out/closed.yaml"
lacks closed 'HUB_REQUIRE_REGISTER_TOKEN'
"${helm[@]}" template unstick "$chart" "${kv[@]}" "${base[@]}" --set registerToken.existingSecret= --set hub.allowOpenSignup=true >"$out/open.yaml"
lacks open 'HUB_REQUIRE_REGISTER_TOKEN'
# one replica: no budget (it would block every node drain)
"${helm[@]}" template unstick "$chart" "${kv[@]}" "${base[@]}" --set replicaCount=1 >"$out/one.yaml"
lacks one 'kind: PodDisruptionBudget'
# longer drain: longer grace period
"${helm[@]}" template unstick "$chart" "${kv[@]}" "${base[@]}" --set hub.drainSec=25 >"$out/drain.yaml"
has drain 'terminationGracePeriodSeconds: 65'
echo "ok - properties"
echo "all chart checks passed"
