#!/usr/bin/env bash
# Kubernetes-level test of the hub image and the Helm chart, on a throw-away kind cluster (see smoke.mjs for what is checked).
# Needs: docker, kind, kubectl, helm, node 22+, openssl; and the image already built:
#   docker build --tag unstick-hub:ci hub && deploy/helm/test/kind-test.sh
# The cluster is deleted at the end (and when the test fails, after its state has been printed). Nothing leaves this machine.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"

IMAGE=${IMAGE:-unstick-hub:ci}
CLUSTER=${CLUSTER:-unstick-ci}
NS=unstick
RELEASE=unstick
CHART=deploy/helm/unstick
VALUES=deploy/helm/test/kind-values.yaml
repo=${IMAGE%:*}
tag=${IMAGE##*:}

for tool in docker kind kubectl helm node openssl; do
  command -v "$tool" >/dev/null || { echo "::error::$tool is required"; exit 1; }
done
docker image inspect "$IMAGE" >/dev/null 2>&1 || { echo "::error::image $IMAGE does not exist; build it first"; exit 1; }

diagnostics() {
  echo "::group::cluster state after a failure"
  kubectl get nodes,pods,svc,pdb,networkpolicy,jobs -A -o wide 2>&1 | tail -n 80 || true
  kubectl -n "$NS" describe pods 2>&1 | tail -n 120 || true
  kubectl -n "$NS" get events --sort-by=.lastTimestamp 2>&1 | tail -n 40 || true
  for p in $(kubectl -n "$NS" get pods -o name 2>/dev/null); do
    echo "--- logs of $p"
    kubectl -n "$NS" logs "$p" --all-containers --tail=60 2>&1 || true
  done
  echo "::endgroup::"
}
finish() {
  status=$?
  if [ "$status" -ne 0 ]; then diagnostics; fi
  kind delete cluster --name "$CLUSTER" >/dev/null 2>&1 || true
  exit "$status"
}
trap finish EXIT

pull() { # the registry sometimes refuses an anonymous pull for a moment
  for try in 1 2 3 4; do
    docker pull --quiet "$1" >/dev/null && return 0
    echo "pull of $1 failed (try $try); waiting"
    sleep $((try * 5))
  done
  echo "::error::could not pull $1"
  return 1
}

echo "== cluster"
kind create cluster --name "$CLUSTER" --config deploy/helm/test/kind-config.yaml --wait 180s
pull postgres:17
pull busybox:1.37 # the network policy test runs a client pod from it
kind load docker-image "$IMAGE" postgres:17 busybox:1.37 --name "$CLUSTER"

echo "== database"
password=$(openssl rand -hex 16)
kubectl apply -f deploy/helm/test/postgres.yaml
kubectl -n unstick-db create secret generic postgres --from-literal=password="$password"
kubectl -n unstick-db rollout status deployment/postgres --timeout=180s

echo "== hub"
kubectl create namespace "$NS"
# The hub has to run under the strictest Pod Security level: a pod that does not meet it is refused by the API server.
kubectl label namespace "$NS" pod-security.kubernetes.io/enforce=restricted pod-security.kubernetes.io/enforce-version=latest
kubectl -n "$NS" create secret generic unstick-db \
  --from-literal=url="postgres://postgres:${password}@postgres.unstick-db.svc.cluster.local:5432/unstick?sslmode=disable"
# A throw-away Apple push key for test 6: generated here, straight into the Secret, never on disk and never from a real account.
openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 | kubectl -n "$NS" create secret generic unstick-apns --from-file=AuthKey.p8=/dev/stdin
helm upgrade --install "$RELEASE" "$CHART" --namespace "$NS" --values "$VALUES" \
  --set image.repository="$repo" --set image.tag="$tag" --wait --timeout 5m

echo "== tests"
NS=$NS RELEASE=$RELEASE CHART=$CHART VALUES=$VALUES IMAGE_REPO=$repo IMAGE_TAG=$tag NODEPORT_BASE=http://127.0.0.1:30080 \
  node deploy/helm/test/smoke.mjs
