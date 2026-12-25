# Unstick hub - Helm chart

Runs the hub (`hub/`, image from `hub/Dockerfile`) as stateless replicas on any Kubernetes, against one plain PostgreSQL 17 that
this chart does not create. Plain Kubernetes objects only; what belongs to one cloud is in an overlay.

```
helm upgrade --install unstick deploy/helm/unstick --namespace unstick \
  --values deploy/helm/unstick/values-gcp.yaml --values my-values.yaml \
  --set image.tag=sha-<commit>
```

## What you have to provide

The chart creates no Secret and holds no secret value; it only names Secrets that already exist (created by Terraform, the cloud's
secret manager through External Secrets or the CSI driver, or by hand). They have to exist **before the first install**, because the
migration job runs before anything else of the release.

| Setting | A Secret that holds | Needed |
|---|---|---|
| `database.existingSecret` (key `url`) | `HUB_DATABASE_URL`, e.g. `postgres://user:password@host:5432/db?sslmode=require` | always |
| `registerToken.existingSecret` (key `token`) | the invitation code for sign-up | unless `hub.registration=closed` |
| `apns.existingSecret` (key `AuthKey.p8`) + `apns.keyId`, `apns.teamId` | the Apple push key, **mounted as a file**, never an environment variable | unless `apns.enabled=false` (then pushes are only logged) |
| `image.tag` or `image.digest` | - | always: there is no default version on purpose |

The pods read Secrets when they start: after changing one, `kubectl rollout restart deployment/unstick`.

The chart refuses to render (`helm template` / `install` fail with a message) when: there is no image version, no database Secret,
sign-up would be open to anyone (no invitation code and not closed), the Apple push setup is incomplete, or an enabled Ingress or
HTTPRoute lacks its host or Gateway. `hub.allowOpenSignup=true` exists for throw-away test clusters only.

## What it deploys

| Object | Notes |
|---|---|
| Deployment | 2 replicas; rolling update with `maxUnavailable: 0`; the container runs as uid 65532 with a read-only root file system, no capabilities, seccomp `RuntimeDefault` (valid under the *restricted* Pod Security level); probes `/healthz` (started, live) and `/readyz` (ready); replicas spread over nodes and zones, best effort |
| migration Job | Helm `pre-install` + `pre-upgrade` hook running `unstick-hub migrate`; pods start with `HUB_AUTO_MIGRATE=0`. Migrations are forward-only and each one must work for the previous version's pods too (old and new pods overlap during a rollout), so `helm rollback` never needs a database restore |
| Service | ClusterIP, port 80 |
| PodDisruptionBudget | `minAvailable: 1`, rendered only when two replicas can exist |
| HorizontalPodAutoscaler | off by default; scale-in is slow because it ends the long-polls of the pods that leave |
| NetworkPolicy | egress only to DNS, the database port and Apple's push servers (`17.0.0.0/8`, port 443); ingress to the API port, and to the metrics port only from `networkPolicy.metricsFrom`. The cluster has to enforce NetworkPolicy |
| Ingress / HTTPRoute | off by default; the overlays turn one on |
| `extraObjects` | any more manifests, rendered as they are (strings are templated): the objects only one cloud has |

### Shutdown and the grace period

On SIGTERM the hub fails `/readyz`, keeps serving for `hub.drainSec` (default 10 s) so the load balancer stops choosing it, ends every
long-poll (clients simply poll again, on another pod), then stops. `terminationGracePeriodSeconds` is derived: `drainSec + 40`.
The load balancer's backend / idle timeout must be **longer than the 50 s long-poll** (the overlays use 65 s).

### Database connections

Each replica opens up to `hub.dbMaxConns` (10) connections plus one dedicated `LISTEN` connection, and a migration needs a few more.
Keep `replicas x (dbMaxConns + 1)` below the database's `max_connections`, counting the largest replica count the autoscaler may reach.
The `LISTEN` connection has to go straight to Postgres, not through a transaction-pooling proxy (PgBouncer, RDS Proxy).

## Overlays

| File | For | State |
|---|---|---|
| `values-gcp.yaml` | GKE (Autopilot): Gateway API Gateway + HTTPRoute, `GCPBackendPolicy` (timeout 65 s), `HealthCheckPolicy` (`/readyz`), 2 proxy hops | rendered and schema-checked in CI for the standard kinds; the GKE-specific objects are written from Google's documentation and **not yet checked on a real cluster** |
| `values-aws.yaml` | EKS + AWS Load Balancer Controller: Ingress with ALB annotations (idle timeout 65 s, health check `/readyz`), 1 proxy hop | rendered and schema-checked in CI; nothing has run on AWS |

The hostnames, certificate names and the certificate ARN in them are placeholders (`hub.example.com`, ...).

## Tests

```
HELM="go run helm.sh/helm/v3/cmd/helm@v3.22.1" deploy/helm/test/render-test.sh   # lint, render every overlay, schemas, guard rails
docker build --tag unstick-hub:ci hub && hub/scripts/check-image.sh unstick-hub:ci
deploy/helm/test/kind-test.sh                                                      # needs docker, kind, kubectl, helm, node
```

`render-test.sh` needs no cluster. `kind-test.sh` builds a two-worker kind cluster with a throw-away PostgreSQL and checks, through
a NodePort Service balanced by kube-proxy (`smoke.mjs`): two ready replicas under the *restricted* level; an answer on one replica
ending a long-poll held on the other; a rolling upgrade (with its migration job) during which no request fails and an open ask and
long-poll survive; deleting a pod and killing one without warning; the disruption budget refusing to evict the last ready replica.
CI runs all three (jobs `helm` and `kubernetes`).
