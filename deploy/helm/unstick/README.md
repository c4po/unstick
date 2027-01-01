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
| migration Job | Helm `pre-install` + `pre-upgrade` hook running `unstick-hub migrate`; pods start with `HUB_AUTO_MIGRATE=0`. Migrations are forward-only and each one must work for the previous version's pods too (old and new pods overlap during a rollout), so `helm rollback` should not need a database restore. That is a convention of this repository, **not yet covered by a test** |
| Service | ClusterIP, port 80 |
| PodDisruptionBudget | `minAvailable: 1`, rendered only when two replicas can exist |
| HorizontalPodAutoscaler | off by default; scale-in is slow because it ends the long-polls of the pods that leave |
| NetworkPolicy | egress to DNS (kube-dns), TCP 5432 to `networkPolicy.postgres.to` (**left empty, any address**: set it to the database's range) and Apple's push servers (`17.0.0.0/8`, port 443); ingress to the API port from `networkPolicy.ingressFrom` (empty = anyone) and to the metrics port only from `networkPolicy.metricsFrom`. The cluster's network plugin has to enforce NetworkPolicy (the chart cannot tell). The migration Job of a *first* install runs before the policy exists (it is not a hook): in a namespace that denies all egress by default, allow DNS and the database for that one run |
| Ingress / HTTPRoute | off by default; the overlays turn one on |
| `cloudObjects`, `extraObjects` | more manifests, rendered as they are (strings are templated). The overlays put the objects only one cloud has in `cloudObjects`; `extraObjects` is yours: a values file of yours that sets it does not remove what the overlay added |

### Shutdown and the grace period

On SIGTERM the hub fails `/readyz`, keeps serving for `hub.drainSec` (default 10 s) so the load balancer stops choosing it, ends every
long-poll (clients simply poll again, on another pod), then stops. `terminationGracePeriodSeconds` is derived: `drainSec + 40`.
The load balancer's response timeout must be **longer than the 50 s long-poll**, and the hub's keep-alive (`hub.idleTimeoutSec`, default 65 s) longer than the
load balancer's idle timeout toward the hub: an AWS ALB's is 60 s by default (the AWS overlay keeps it at 60 and the hub's default), Google's external
Application Load Balancer keeps backend connections for 600 s, so the GCP overlay sets `hub.idleTimeoutSec: 620`. The overlays set `drainSec: 25`, more
than the default, for the time a load balancer's health checks need to notice (a first guess; measure it in G6). The figures are from the providers'
documentation, not yet seen on a real load balancer.

### Database connections

Each replica opens up to `hub.dbMaxConns` (10) connections plus one dedicated `LISTEN` connection, and a migration needs a few more.
Keep `replicas x (dbMaxConns + 1)` below the database's `max_connections`, counting the largest replica count the autoscaler may reach.
The `LISTEN` connection has to go straight to Postgres, not through a transaction-pooling proxy (PgBouncer, RDS Proxy).

## Overlays

| File | For | State |
|---|---|---|
| `values-gcp.yaml` | GKE (Autopilot) behind Private Service Connect: the Service becomes an **internal** load balancer (`type: LoadBalancer`, annotation `networking.gke.io/load-balancer-type: Internal`) and a `ServiceAttachment` publishes it to the one project in `gcp.edgeProject` (accept list), taking its addresses from the subnet `gcp.pscNatSubnet`; no Gateway, route or certificate (the public load balancer, with its certificate and its 65 s backend timeout, is in `deploy/terraform/gcp-edge`). Also a Google Managed Prometheus `PodMonitoring` for the metrics port, 2 proxy hops, hub keep-alive 620 s, memory request = limit (Autopilot sets limits equal to requests). The subnet is made by `deploy/terraform/gcp`; the official service's values are `deploy/values/prod-gcp.yaml` | rendered and schema-checked in CI for the standard kinds; the GKE-specific objects are written from Google's documentation and **not yet checked on a real cluster** |
| `values-aws.yaml` | EKS + AWS Load Balancer Controller: Ingress with ALB annotations (idle timeout 60 s, health check `/readyz`), 1 proxy hop. Label the namespace `elbv2.k8s.aws/pod-readiness-gate-inject=enabled` **before** installing, so that a rolling update waits until the load balancer has registered the new pods | rendered and schema-checked in CI; nothing has run on AWS |

The host names and the AWS certificate ARN in them are placeholders (`hub.example.com`, ...). `gcp.pscNatSubnet` defaults to the name `deploy/terraform/gcp` creates (CI checks that they agree); `gcp.edgeProject` has no default, on purpose (it is a project of yours: the deploy workflow passes it) and the GCP overlay refuses to render without it.

## Tests

```
HELM="go run helm.sh/helm/v3/cmd/helm@v3.22.1" deploy/helm/test/render-test.sh   # lint, render every overlay, schemas, guard rails
docker build --tag unstick-hub:ci hub && hub/scripts/check-image.sh unstick-hub:ci
deploy/helm/test/kind-test.sh                                                      # needs docker, kind, kubectl, helm, node
```

`render-test.sh` needs no cluster. `kind-test.sh` builds a two-worker kind cluster with a throw-away PostgreSQL and checks, through
a NodePort Service balanced by kube-proxy (`smoke.mjs`): two ready replicas under the *restricted* level; an answer on one replica
ending a long-poll held on the other; a rolling upgrade (with its migration job) during which no request fails and an open ask and
long-poll survive (and the pods really were replaced); deleting a pod and killing one without warning; the disruption budget refusing to evict the last
ready replica; the Apple push key mounted from a Secret (a generated throw-away key) and read by the hub; and, from a pod in another namespace, the
API port reachable and the metrics port blocked by the NetworkPolicy.
CI runs all three (jobs `helm` and `kubernetes`).
