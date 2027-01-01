# Unstick on Google Cloud - Terraform

> **Only want to try it, cheaply?** [`../gcp-poc`](../gcp-poc/README.md) runs the whole hub on one free-tier VM in one project
> (about $0-4 a month), applied from GitHub Actions. What follows is the production design.

The hub runs in **two** Google Cloud projects, each with its own Terraform root and its own state:

| Root | Project | Holds |
|---|---|---|
| `deploy/terraform/gcp` (this one) | the **workload** project ("B": the one whose billing may forbid public addresses) | the cluster, the database, the secrets, the deploy identity, the alerts about them. **Nothing in it has a public address.** |
| `deploy/terraform/gcp-edge` ([README](../gcp-edge/README.md)) | the **edge** project ("A") | only the public entrance: a regional external Application Load Balancer, its address and certificate, and the alerts about them |

```
client -> regional external Application Load Balancer (edge, Standard network tier, one forwarding rule)
       -> Private Service Connect NEG -> service attachment (workload)
       -> internal passthrough Network Load Balancer (the chart's Service) -> the hub's pods -> Cloud SQL (private IP)
pods -> the internet (Apple push, image registry): Cloud NAT in the workload project, never through the edge
```

This root builds everything in the workload project and nothing outside it:

| File | What |
|---|---|
| `apis.tf` | the Google APIs that are switched on |
| `network.tf` | a VPC of its own, a subnet with ranges for pods and services, Cloud Router + Cloud NAT, and the **Private Service Connect NAT subnet** that the service attachment takes its addresses from |
| `gke.tf` | a regional **Autopilot** cluster (private nodes, managed Prometheus) and the minimal service account its nodes run as |
| `sql.tf` | **Cloud SQL for PostgreSQL 17**, private address only, TLS required, daily backups (14 kept) and point-in-time recovery (7 days) |
| `secrets.tf` | three Secret Manager secrets: the database URL (filled by Terraform) and two empty ones you fill |
| `iam.tf` | the deploy service account and the Workload Identity Federation that lets one GitHub workflow act as it |
| `monitoring.tf` | the email channel and the alerts about the hub and the database |

Shared by both roots, one level up: `bootstrap-state.sh` (makes the bucket Terraform's state lives in; Terraform cannot make its own) and
`check.sh` (what CI runs: format, validate, lint of both roots, and that the names the chart/values/workflows rely on are the ones made here).

**The service attachment is not in Terraform.** GKE makes it from the chart's `ServiceAttachment` object, because GKE generates the name
of the internal load balancer's forwarding rule that it has to point at, and Google warns that a load balancer that a service attachment
uses cannot be changed or deleted by hand. What Terraform makes here is the subnet it needs; the edge root then connects to the attachment
by its URL (step 10).

**Status: never applied.** Everything here was written from the providers' and Google's documentation and checked statically
(`terraform validate`, tflint, `check.sh`). The first `terraform plan` is the first contact with the real APIs: read it, and if it
or the apply complains about anything, that is information, not a failure of yours.

**You run Terraform, not CI.** CI only runs `check.sh` (no credentials, no state). Nothing in this repository can create, change or
delete a cloud resource on its own: the deploy workflow can only talk to the cluster and read three secrets (`iam.tf`).

## Before you start (once)

- Two Google Cloud **projects** with **billing** linked, created by you in the console: the workload project (group billing) and the edge
  project (the one that pays for the public entrance). Terraform builds inside them. Your Google account needs to be an *Owner* of both
  (it creates service accounts, IAM bindings and a workload identity pool).
- On your machine: `gcloud`, `terraform` >= 1.11, `gh` (logged in), `jq`.
- `gcloud auth login` and `gcloud auth application-default login`.
- The domain you will serve the hub at, and the power to add DNS records for it.
- If the workload project's network is a **Shared VPC** from a host project (rather than the project owning its network, as here),
  `network.tf` changes: the VPC and subnets would be the host project's and the service attachment's NAT subnet would be created there.
  Say so before applying.

## Steps

### 1. The state buckets

```
deploy/terraform/bootstrap-state.sh <workload-project-id> [region]
deploy/terraform/bootstrap-state.sh <edge-project-id> [region]
```

Each tells you what it will do and asks first. The buckets are private, versioned, and only you should have access to them (see "What is
in the state" below).

### 2. The workload project: plan and apply

```
cd deploy/terraform/gcp
cp terraform.tfvars.example terraform.tfvars      # fill it in; git ignores this file
terraform init -backend-config="bucket=<workload-project-id>-tfstate"
terraform plan -out=tfplan
```

Read the plan. Then `terraform apply tfplan`. The cluster and the database each take 10-15 minutes. If the apply stops on an API
that "has not been used" or "is not enabled", it was switched on a moment ago and has not spread yet: wait a minute and run
`terraform apply` again, it carries on.

### 3. The edge project: first apply (the address and the certificate)

```
cd ../gcp-edge
cp terraform.tfvars.example terraform.tfvars      # fill it in; leave psc_service_attachment empty for now
terraform init -backend-config="bucket=<edge-project-id>-tfstate"
terraform plan -out=tfplan && terraform apply tfplan
```

With `psc_service_attachment` empty it makes only the network, the address and the certificate: the attachment does not exist until
step 9. Details, and the reasons for the two applies, are in [`../gcp-edge/README.md`](../gcp-edge/README.md).

### 4. Prove the domain to Google (certificate)

```
terraform output dns_authorization_record       # in deploy/terraform/gcp-edge
```

Add that **CNAME** record to the DNS of your domain (name, type and data exactly as printed). This is only a validation record: it
sends no traffic anywhere, so it can be added days before you switch. Google then issues the certificate, within minutes to an hour:

```
gcloud certificate-manager certificates describe unstick-hub --location=<region> --project=<edge-project-id> --format='value(managed.state)'
```

`ACTIVE` means done (`PROVISIONING` is waiting for the record). It has to be `ACTIVE` before step 10.

### 5. Fill the two secrets that Terraform does not know

```
gcloud secrets versions add unstick-apns-key --project=<workload-project-id> --data-file=<path to the production AuthKey_XXXXXXXXXX.p8>
printf '%s' "$(openssl rand -base64 18)" | gcloud secrets versions add unstick-register-token --project=<workload-project-id> --data-file=-
```

The first is the Apple Push key (it must be a key that allows **Production**; the key ID and team ID are in
`deploy/values/prod-gcp.yaml`). The second is the invitation code for sign-up: read it back with
`gcloud secrets versions access latest --secret=unstick-register-token --project=<workload-project-id>` to put it in the App Review notes. Neither
passes through Terraform or its state.

### 6. The alert mailbox

Each project sends its own alerts: Google emails a verification link to `alert_email` from each. Click both once; until then no alert is
delivered.

### 7. Tell GitHub where things are

The workflows read repository variables (names and addresses, not secrets). Each root prints its own:

```
for root in gcp gcp-edge; do
  (cd deploy/terraform/$root && terraform output -json github_variables) | jq -r 'to_entries[] | [.key, .value] | @tsv'
done | while IFS=$'\t' read -r name value; do gh variable set "$name" --repo <owner>/<repo> --body "$value"; done
```

The two switches are separate, on purpose, and yours: `gh variable set PUBLISH_ENABLED --repo <owner>/<repo> --body true` and (later)
`DEPLOY_ENABLED`. The `production` environment is created by GitHub the first time the deploy workflow runs; it has no reviewer (running
the workflow by hand is the gate), and you can add one in the environment's settings if you want a second pair of eyes. The Google
side only accepts a job that runs in that environment, on `main`, in this repository, from the file `deploy-hub.yml` (`iam.tf`). Because
the branch is the real lock, protect `main` (require pull requests) and consider adding a required reviewer to the environment.

`EDGE_PROJECT_ID` is one of them: it is what the chart puts on the service attachment's accept list, so that **only that project** can
connect. It is a variable and not in `deploy/values/prod-gcp.yaml` because this repository is public.

### 8. Publish the image

Actions > **Publish hub image** > Run workflow (on `main`). It builds, checks, pushes `ghcr.io/<owner>/<repo>/hub:sha-<commit>` and
signs it; the run summary shows the **digest**. (`PUBLISH_ENABLED=true` is already set and the workflow has run once on `main`: the package
`ghcr.io/c4po/unstick/hub` is public and holds a signed image. Running it again is only needed after a change to `hub/`.) If a package is
ever created private, open it (your profile or organization > Packages > hub > Package settings) and **change its visibility to Public**,
or the cluster cannot pull it. The deploy workflow checks that and tells you.

### 9. Deploy (this makes the internal load balancer and the service attachment)

`gh variable set DEPLOY_ENABLED --repo <owner>/<repo> --body true`, then Actions > **Deploy hub** > Run workflow, with the digest. It
verifies the signature, copies the secrets into the cluster, runs `helm upgrade --install --atomic` (a failed upgrade rolls back by
itself), waits until GKE has published the service attachment, and calls the hub **inside the cluster** (through a port-forward), so it
works before the edge exists.

Then read the attachment's URL. The workflow does not print it (it contains the workload project's ID and the logs of a public repository are
public):

```
gcloud container clusters get-credentials unstick --region <region> --project <workload-project-id>
kubectl -n unstick get pods,service,serviceattachment
kubectl -n unstick get serviceattachment unstick -o jsonpath='{.status.serviceAttachmentURL}'; echo
```

### 10. Connect the edge (the second apply)

Put that URL (or just its `projects/.../serviceAttachments/...` part) in `psc_service_attachment` in `deploy/terraform/gcp-edge/terraform.tfvars`
and apply the edge root again. It makes the load balancer (Private Service Connect NEG, backend service, URL map, HTTPS proxy with the
certificate, forwarding rule). Then check the connection:

```
terraform output psc_connection_status          # ACCEPTED
```

`PENDING` means the attachment does not accept the edge project (`EDGE_PROJECT_ID` is not the edge's project ID). Then run **Deploy hub**
once more with "edge" ticked: it calls `https://<domain>/readyz` through the load balancer's own address, so it works **before DNS points
anywhere**.

You can also look at it by hand:

```
curl --resolve <domain>:443:$(terraform output -raw static_ip) https://<domain>/v1/capabilities
```

### 11. Switch (phase G6 of the plan)

Point the domain's **A record** at `terraform output static_ip` (edge root). Then set `enable_uptime_check = true` in the edge's
`terraform.tfvars` and apply (it alerts when `/healthz` fails, so it only makes sense once the record is live). The list of things to
verify on the real load balancer, and a real Apple push from a TestFlight build, is in `docs/DEPLOY.md`.

## What the deploy account can do

It is a service account that only GitHub's `production` job can act as. It holds `roles/container.developer` (project-wide, there is one
cluster) and `roles/container.clusterViewer`, and, on the three secrets only, `secretAccessor` and `viewer`. Google's `container.developer`
role is broad *inside the cluster*: it can read every Kubernetes Secret, run `exec` in pods and create service-account tokens. It cannot
edit any Google Cloud resource, change IAM, or touch the cluster's own settings. The deploy has to read the three secrets anyway, so what
this adds is the rest of the cluster, which holds nothing else. If that ever stops being true, replace the role with `clusterViewer` plus a
Kubernetes RoleBinding for the `unstick` namespace. It has no access to the edge project at all.

## What is in the state

The database password is generated by Terraform (`random_password`), and so it is **in the state in clear text**, as is the secret
version that holds the connection URL. `sensitive = true` hides it from the screen, not from the file. What protects it: the bucket is
private and versioned, only your account can read it, and the database accepts connections from the private network only.
Do not commit, share or paste a state file or a plan file. The Apple key and the invitation code are not in it. (The edge root's state
holds nothing secret.)
To take the password out of the state later, switch to write-only attributes (`password_wo`, `secret_data_wo`) with an ephemeral
`random_password`; that needs a version counter bumped on purpose to rotate, which is why it is not done yet.

## Cost

An estimate made from published list prices in `us-central1`, **not a quote**: check Google's price calculator before you create anything.

- **Workload project, about $85-90 a month**: Cloud SQL about $49 (the largest item), the internal load balancer's forwarding rule
  about $18, pods about $8, NAT about $6, storage and monitoring a few dollars. The GKE management fee is covered by Google's monthly free
  credit **if no other cluster in the same billing account uses it**.
- **Edge project, about $20 a month**: the external load balancer's one forwarding rule (about $18 for the first five) and the address.
  Standard network tier makes the outbound traffic to clients cheaper than Premium.
- **Traffic**: both load balancers charge data processing (about $0.008 per GiB), and Private Service Connect charges its consumer data
  processing ($0.01 per GiB) to the edge project. At this hub's traffic (small requests, a few thousand a day) that is cents.

So the split costs about **$20 a month more** than one project would, and the edge project's share is only its own forwarding rule,
address and traffic. Whether the split is acceptable for your organisation (billing, audit, who owns what is publicly reachable) is a
decision for you to settle with whoever is responsible for it; a scoped organisation-policy exception for one project is the longer-term way.

## Day two

- **Rotate the database password**: `terraform apply -replace=random_password.db`, then run **Deploy hub** again straight away (new
  connections with the old password fail until the pods restart with the new one).
- **Rotate the Apple key or the invitation code**: `gcloud secrets versions add ...` as in step 5, then run **Deploy hub** with the
  current digest. The deploy puts the secrets' version numbers on the pods, so a new version restarts them and an unchanged one does not.
- **A bigger database**: change `db_tier` and apply (the instance restarts).
- **Restore drill** (do it once, before anyone depends on this): clone the instance to a point in time
  (`gcloud sql instances clone unstick-pg unstick-pg-drill --point-in-time=<UTC timestamp>`; check Google's current documentation for
  the flags), look at the data, delete the clone.
- **Alerts before the first deploy**: the retention alert also fires when its metric is *absent* (a hub that never ran the job), so it
  emails about an hour after the apply if no hub is running yet. That is expected until the first deploy.
- **Changing the service or the service attachment**: Google does not allow the internal load balancer to be changed once a service
  attachment uses it. To change the Service's load balancer settings, delete the `ServiceAttachment` and the Service
  (`kubectl delete`), run **Deploy hub**, then give the edge root the new attachment URL (a new one has a new generated name).
- **Delete everything**, in this order: `terraform destroy` in the edge root first (it drops the connection), `helm uninstall unstick -n unstick`
  (it deletes the service attachment: the NAT subnet cannot be deleted while one uses it), then the workload root. The cluster and the
  instance both refuse: set `deletion_protection = false` in `gke.tf` and `sql.tf` AND `deletion_protection_enabled = false` in the
  instance's `settings`, apply, then `terraform destroy`. A deleted Cloud SQL instance name and a deleted workload identity pool ID cannot
  be reused for a while, and the peering to Google's services cannot be removed while the instance still exists: if the destroy stops
  there, run it again later (the provider's `deletion_policy = "ABANDON"` on `google_service_networking_connection` is the usual way
  around it).
- **Provider updates**: Dependabot proposes them weekly for both roots (`.terraform.lock.hcl` pins the exact versions); `check.sh` in CI must pass.

## What could still go wrong on the first run (and where to look)

Nothing below has been seen yet; each is a place where this code is a reading of documentation rather than an observation.

- *The migration job says `permission denied for schema public`.* The `unstick` database user is created by Terraform; whether it may
  create tables in `public` on a Cloud SQL PostgreSQL 17 database depends on who owns the database. If it fails, connect once as the
  `postgres` user from a throw-away pod and `GRANT ALL ON SCHEMA public TO unstick;`.
- *Pods cannot reach the database.* The path is: pod -> VPC peering to the reserved range -> instance. The chart's network policy only
  allows `private_services_cidr`; `check.sh` makes sure the values file and the Terraform agree on it.
- *Pods cannot pull the image.* The package is still private, or the node's route through Cloud NAT is wrong.
- *The Service never gets an address, or the ServiceAttachment never gets a URL.* `kubectl -n unstick describe service unstick` and
  `kubectl -n unstick describe serviceattachment unstick` show what the controller says. Common reasons: the NAT subnet's name
  (`gcp.pscNatSubnet`), region or purpose (`PRIVATE_SERVICE_CONNECT`) does not match; the cluster's version is older than the
  `networking.gke.io/v1` ServiceAttachment needs (GKE 1.23.3 or later); the HTTP load balancing add-on is off.
- *`psc_connection_status` stays `PENDING`.* The attachment's accept list does not contain the edge project: compare the repository
  variable `EDGE_PROJECT_ID` with the edge's `project_id`. A fix needs a deploy (it changes the attachment's accept list); the pending connection should then turn `ACCEPTED`.
- *The load balancer answers 502 or 503.* It reaches the attachment but not the hub. A Private Service Connect backend connects to the
  Service's port (80, `service.port`), not to the container's 8080; check that the pods are ready and that the Service's internal
  load balancer has an address (`kubectl -n unstick get service`).
- *The edge's second apply rejects the backend's balancing mode.* Terraform's backend block defaults to `UTILIZATION`, which Google's
  documentation does not list for Private Service Connect NEGs (it is not documented either way). If the apply refuses, set
  `balancing_mode` explicitly in `gcp-edge/load_balancer.tf` to what the error message names.
- *The edge's second apply refuses the proxy because the certificate is not active.* Wait for step 4's `ACTIVE`.
- *The client's address in the hub's records is wrong.* The hub reads `X-Forwarded-For` and trusts the last `hub.trustedProxyHops`
  entries (2: the client's address and the load balancer's). If a rule adds a hop in between, the value changes: compare
  `X-Forwarded-For` on a real request.
- *Long polls are cut at 30 s.* The load balancer's backend timeout (`timeout_sec` in `gcp-edge/load_balancer.tf`, 65 s) did not apply, or
  something else in the path times out first.
- *The first deploy times out.* A brand-new Autopilot cluster has no nodes until the first pod waits for one; the migration job has 15
  minutes (`deploy/values/prod-gcp.yaml`) and the whole upgrade 20. If it still rolls back, run the deploy again: the nodes exist by then.
- *A pod cannot resolve a name* (for example `api.push.apple.com`). The chart's network policy allows DNS to `kube-dns` in `kube-system`.
  Google documents NodeLocal DNSCache as always on in Autopilot and says no extra rule is needed on Dataplane V2, but this was not
  confirmed: if lookups fail, set `networkPolicy.dns.extraTo` in the values file.
- *The metrics target is down in Managed Prometheus.* `prod-gcp.yaml` lets the collectors in `gmp-system` reach the metrics port; Google
  gives no guidance on network policy for them, so check that the PodMonitoring target is up after the first deploy.
- *An alert fires at once or never.* The PromQL alerts were written against metric names and labels from the documentation, with
  metric validation switched off because the metrics do not exist yet. Compare each query with what Metrics Explorer shows.
