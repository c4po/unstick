# Unstick on Google Cloud - Terraform

Builds everything the hub needs in ONE Google Cloud project, and nothing outside it:

| File | What |
|---|---|
| `apis.tf` | the Google APIs that are switched on |
| `network.tf` | a VPC of its own, a subnet with ranges for pods and services, Cloud Router + Cloud NAT, a firewall rule for the load balancer's health checks |
| `gke.tf` | a regional **Autopilot** cluster (private nodes, Gateway API, managed Prometheus) and the minimal service account its nodes run as |
| `sql.tf` | **Cloud SQL for PostgreSQL 17**, private address only, TLS required, daily backups (14 kept) and point-in-time recovery (7 days) |
| `secrets.tf` | three Secret Manager secrets: the database URL (filled by Terraform) and two empty ones you fill |
| `ingress.tf` | a reserved global IP, the Certificate Manager certificate (Google-managed, DNS-validated) and certificate map the chart's Gateway uses, and an optional Cloud Armor rate limit |
| `iam.tf` | the deploy service account and the Workload Identity Federation that lets one GitHub workflow act as it |
| `monitoring.tf` | the email channel, an optional uptime check, and ten alerts |
| `bootstrap-state.sh` | makes the bucket Terraform's state lives in (Terraform cannot make its own) |
| `check.sh` | what CI runs: format, validate, lint, and that the names the chart/values/workflows rely on are the ones made here |

**Status: never applied.** Everything here was written from the providers' and Google's documentation and checked statically
(`terraform validate`, tflint, `check.sh`). The first `terraform plan` is the first contact with the real APIs: read it, and if it
or the apply complains about anything, that is information, not a failure of yours.

**You run Terraform, not CI.** CI only runs `check.sh` (no credentials, no state). Nothing in this repository can create, change or
delete a cloud resource on its own: the deploy workflow can only talk to the cluster and read three secrets (`iam.tf`).

## Before you start (once)

- A Google Cloud **project** with **billing** linked, created by you in the console. Terraform builds inside it. Your Google account
  needs to be an *Owner* of the project (it creates service accounts, IAM bindings and a workload identity pool).
- On your machine: `gcloud`, `terraform` >= 1.11, `gh` (logged in), `jq`.
- `gcloud auth login` and `gcloud auth application-default login`.
- The domain you will serve the hub at, and the power to add DNS records for it.

## Steps

### 1. The state bucket

```
deploy/terraform/gcp/bootstrap-state.sh <project-id> [region]
```

It tells you what it will do and asks first. The bucket is private, versioned, and only you should have access to it (see "What is in
the state" below).

### 2. Plan and apply

```
cd deploy/terraform/gcp
cp terraform.tfvars.example terraform.tfvars      # fill it in; git ignores this file
terraform init -backend-config="bucket=<project-id>-tfstate"
terraform plan -out=tfplan
```

Read the plan. Then `terraform apply tfplan`. The cluster and the database each take 10-15 minutes. If the apply stops on an API
that "has not been used" or "is not enabled", it was switched on a moment ago and has not spread yet: wait a minute and run
`terraform apply` again, it carries on.

### 3. Prove the domain to Google (certificate)

```
terraform output dns_authorization_record
```

Add that **CNAME** record to the DNS of your domain (name, type and data exactly as printed). This is only a validation record: it
sends no traffic anywhere, so it can be added days before you switch. Google then issues the certificate, within minutes to an hour:

```
gcloud certificate-manager certificates describe unstick-certificate --project=<project-id> --format='value(managed.state)'
```

`ACTIVE` means done (`PROVISIONING` is waiting for the record).

### 4. Fill the two secrets that Terraform does not know

```
gcloud secrets versions add unstick-apns-key --project=<project-id> --data-file=<path to the production AuthKey_XXXXXXXXXX.p8>
printf '%s' "$(openssl rand -base64 18)" | gcloud secrets versions add unstick-register-token --project=<project-id> --data-file=-
```

The first is the Apple Push key (it must be a key that allows **Production**; the key ID and team ID are in
`deploy/values/prod-gcp.yaml`). The second is the invitation code for sign-up: read it back with
`gcloud secrets versions access latest --secret=unstick-register-token --project=<project-id>` to put it in the App Review notes. Neither
passes through Terraform or its state.

### 5. The alert mailbox

Google emails a verification link to `alert_email`. Click it once; until then no alert is delivered.

### 6. Tell GitHub where things are

The workflows read repository variables (names and addresses, not secrets). Terraform prints them all:

```
terraform output -json github_variables | jq -r 'to_entries[] | [.key, .value] | @tsv' |
  while IFS=$'\t' read -r name value; do gh variable set "$name" --repo <owner>/<repo> --body "$value"; done
```

The two switches are separate, on purpose, and yours: `gh variable set PUBLISH_ENABLED --repo <owner>/<repo> --body true` and (later)
`DEPLOY_ENABLED`. The `production` environment is created by GitHub the first time the deploy workflow runs; it has no reviewer (running
the workflow by hand is the gate), and you can add one in the environment's settings if you want a second pair of eyes. The Google
side only accepts a job that runs in that environment, on `main`, in this repository, from the file `deploy-hub.yml` (`iam.tf`). Because
the branch is the real lock, protect `main` (require pull requests) and consider adding a required reviewer to the environment.

### 7. Publish the image

Actions > **Publish hub image** > Run workflow (on `main`). It builds, checks, pushes `ghcr.io/<owner>/<repo>/hub:sha-<commit>` and
signs it; the run summary shows the **digest**. (`PUBLISH_ENABLED=true` is already set and the workflow has run once on `main`: the package
`ghcr.io/c4po/unstick/hub` is public and holds a signed image. Running it again is only needed after a change to `hub/`.) If a package is
ever created private, open it (your profile or organization > Packages > hub > Package settings) and **change its visibility to Public**,
or the cluster cannot pull it. The deploy workflow checks that and tells you.

### 8. Deploy

`gh variable set DEPLOY_ENABLED --repo <owner>/<repo> --body true`, then Actions > **Deploy hub** > Run workflow, with the digest. It
verifies the signature, copies the secrets into the cluster, runs `helm upgrade --install --atomic` (a failed upgrade rolls back by
itself) and calls the hub through the load balancer's own address, so it works **before DNS points anywhere**. The first time, the
Gateway needs a few minutes, and the call only works once the certificate is `ACTIVE`: if you deployed before step 3 finished, untick
"smoke" for that run.

You can look around before any traffic exists:

```
gcloud container clusters get-credentials unstick --region <region> --project <project-id>
kubectl -n unstick get pods,gateway,httproute
curl --resolve <domain>:443:$(terraform output -raw static_ip) https://<domain>/v1/capabilities
```

### 9. Switch (phase G6 of the plan)

Point the domain's **A record** at `terraform output static_ip`. Then set `enable_uptime_check = true` in `terraform.tfvars` and apply
(it alerts when `/healthz` fails, so it only makes sense once the record is live). The list of things to verify on the real load
balancer, and a real Apple push from a TestFlight build, is in `docs/DEPLOY.md`.

## What the deploy account can do

It is a service account that only GitHub's `production` job can act as. It holds `roles/container.developer` (project-wide, there is one
cluster) and `roles/container.clusterViewer`, and, on the three secrets only, `secretAccessor` and `viewer`. Google's `container.developer`
role is broad *inside the cluster*: it can read every Kubernetes Secret, run `exec` in pods and create service-account tokens. It cannot
edit any Google Cloud resource, change IAM, or touch the cluster's own settings. The deploy has to read the three secrets anyway, so what
this adds is the rest of the cluster, which holds nothing else. If that ever stops being true, replace the role with `clusterViewer` plus a
Kubernetes RoleBinding for the `unstick` namespace.

## What is in the state

The database password is generated by Terraform (`random_password`), and so it is **in the state in clear text**, as is the secret
version that holds the connection URL. `sensitive = true` hides it from the screen, not from the file. What protects it: the bucket is
private and versioned, only your account can read it, and the database accepts connections from the private network only.
Do not commit, share or paste a state file or a plan file. The Apple key and the invitation code are not in it.
To take the password out of the state later, switch to write-only attributes (`password_wo`, `secret_data_wo`) with an ephemeral
`random_password`; that needs a version counter bumped on purpose to rotate, which is why it is not done yet.

## Cost

About **$85-90 a month** at list prices in `us-central1`: Cloud SQL about $49 (the largest item), the load balancer about $18, pods
about $8, NAT about $6, storage and monitoring a few dollars. The GKE management fee is covered by Google's monthly free credit
**if no other cluster in the same billing account uses it**. It is an estimate made from published unit prices, not a quote: check
Google's price calculator before you create anything.

## Day two

- **Rotate the database password**: `terraform apply -replace=random_password.db`, then run **Deploy hub** again straight away (new
  connections with the old password fail until the pods restart with the new one).
- **Rotate the Apple key or the invitation code**: `gcloud secrets versions add ...` as in step 4, then run **Deploy hub** with the
  current digest. The deploy puts the secrets' version numbers on the pods, so a new version restarts them and an unchanged one does not.
- **A bigger database**: change `db_tier` and apply (the instance restarts).
- **Restore drill** (do it once, before anyone depends on this): clone the instance to a point in time
  (`gcloud sql instances clone unstick-pg unstick-pg-drill --point-in-time=<UTC timestamp>`; check Google's current documentation for
  the flags), look at the data, delete the clone.
- **Alerts before the first deploy**: the retention alert also fires when its metric is *absent* (a hub that never ran the job), so it
  emails about an hour after the apply if no hub is running yet. That is expected until the first deploy.
- **Delete everything**: the cluster and the instance both refuse. Set `deletion_protection = false` in `gke.tf` and
  `sql.tf` AND `deletion_protection_enabled = false` in the instance's `settings`, apply, then `terraform destroy`. A deleted Cloud SQL
  instance name and a deleted workload identity pool ID cannot be reused for a while, and the peering to Google's services cannot be
  removed while the instance still exists: if the destroy stops there, run it again later (the provider's `deletion_policy = "ABANDON"` on
  `google_service_networking_connection` is the usual way around it).
- **Provider updates**: Dependabot proposes them weekly (`.terraform.lock.hcl` pins the exact versions); `check.sh` in CI must pass.

## What could still go wrong on the first run (and where to look)

Nothing below has been seen yet; each is a place where this code is a reading of documentation rather than an observation.

- *The migration job says `permission denied for schema public`.* The `unstick` database user is created by Terraform; whether it may
  create tables in `public` on a Cloud SQL PostgreSQL 17 database depends on who owns the database. If it fails, connect once as the
  `postgres` user from a throw-away pod and `GRANT ALL ON SCHEMA public TO unstick;`.
- *Pods cannot reach the database.* The path is: pod -> VPC peering to the reserved range -> instance. The chart's network policy only
  allows `private_services_cidr`; `check.sh` makes sure the values file and the Terraform agree on it.
- *Pods cannot pull the image.* The package is still private, or the node's route through Cloud NAT is wrong.
- *The Gateway never gets an address.* `kubectl -n unstick describe gateway unstick` shows what the controller says; common reasons are a
  certificate map name that does not match, or the Gateway API not being enabled yet on the cluster.
- *The first deploy times out.* A brand-new Autopilot cluster has no nodes until the first pod waits for one; the migration job has 15
  minutes (`deploy/values/prod-gcp.yaml`) and the whole upgrade 20. If it still rolls back, run the deploy again: the nodes exist by then.
- *A pod cannot resolve a name* (for example `api.push.apple.com`). The chart's network policy allows DNS to `kube-dns` in `kube-system`.
  Google documents NodeLocal DNSCache as always on in Autopilot and says no extra rule is needed on Dataplane V2, but this was not
  confirmed: if lookups fail, set `networkPolicy.dns.extraTo` in the values file.
- *The metrics target is down in Managed Prometheus.* `prod-gcp.yaml` lets the collectors in `gmp-system` reach the metrics port; Google
  gives no guidance on network policy for them, so check that the PodMonitoring target is up after the first deploy.
- *A health check fails although the pod is fine.* The firewall rule in `network.tf` allows Google's ranges on the hub's port only.
- *An alert fires at once or never.* The PromQL alerts were written against metric names and labels from the documentation, with
  metric validation switched off because the metrics do not exist yet. Compare each query with what Metrics Explorer shows.
