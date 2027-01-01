# Proof of concept on Google Cloud: one VM

The cheapest way to have the hub running somewhere real to try the app against: **one `e2-micro` VM** that runs Postgres 17, the hub and
Caddy (which gets the TLS certificate and forwards to the hub). One project, no load balancer, no Kubernetes, no Cloud SQL.

It is **not** the production design (that is [`../gcp`](../gcp/README.md) + [`../gcp-edge`](../gcp-edge/README.md): several hub replicas on
GKE, Cloud SQL, a load balancer in front). Here there is one machine and one copy of the database: if the VM is down, the hub is down,
and there are **no backups** unless you make them (see "Day two"). Good for: trying the app, the agent hooks, push, a demo. Not for
anyone who depends on it.

## What it makes

22 resources in one project, nothing outside it is touched:

- a network of its own with one subnet, and two firewall rules: ports 80 and 443 from anywhere, SSH **only** through Identity-Aware Proxy
  (`gcloud compute ssh --tunnel-through-iap`; no port 22 on the internet). The project's default network is not used;
- the VM (`e2-micro`, Debian 12, shielded, OS Login), a reserved external address (the URL keeps working when the VM is replaced), a
  10 GB boot disk and a 20 GB **data disk** (the database and the certificates; it survives replacing the VM);
- three secrets in Secret Manager (database password and sign-up invitation code made by Terraform; the Apple key is an empty shell
  for you to fill) and the VM's own service account, which may read those three and nothing else.

What runs on the VM is [`startup.sh`](startup.sh): read it, it is one page.

## What it costs

The free-tier terms are from Google's free-tier page; the list prices are from memory and were not re-checked. **Nothing was measured on a
bill** (look at the billing console after a day):

| | |
|---|---|
| VM `e2-micro`, 30 GB of *standard* disk (10 + 20), 1 GB of outbound traffic | **free**, in `us-central1`, `us-west1` or `us-east1`, for one VM per billing account. If the billing account already runs another free `e2-micro`, this one is billed (about $6–7 a month) |
| the reserved external address, in use | about **$3.65 a month** ($0.005 an hour; Google's free-tier page says the VM's address is free, another source says it is billed: assume it is) |
| outbound traffic beyond the free gigabyte | cents: the hub's traffic is small |
| Secret Manager (3 secrets), Let's Encrypt, sslip.io | free or cents |

So about **$0–4 a month**. `terraform destroy` (below) takes all of it away.

## Before the first run (once, by hand, as an Owner of the project)

The workflow logs in to Google Cloud without any stored key. Google trusts GitHub's OIDC token only when it says: this repository (by its
numeric ID), the `terraform` environment, the `main` branch, and the workflow file `terraform.yml`. Make that trust yourself, once
(the service account is the one thing in this setup that can change the project, so it is made by you, not by Terraform):

```sh
P=<project-id>; PN=$(gcloud projects describe $P --format='value(projectNumber)')      # the PROJECT number; the organization has another
read -r REPO_ID OWNER_ID < <(gh api repos/<owner>/<repo> --jq '"\(.id) \(.owner.id)"')     # numeric IDs, not names

gcloud services enable iam.googleapis.com iamcredentials.googleapis.com sts.googleapis.com \
  cloudresourcemanager.googleapis.com serviceusage.googleapis.com --project $P
gcloud iam service-accounts create unstick-terraform --project $P --display-name "Unstick Terraform (GitHub Actions)"
gcloud iam workload-identity-pools create github-terraform --project $P --location global
gcloud iam workload-identity-pools providers create-oidc github --project $P --location global --workload-identity-pool github-terraform \
  --issuer-uri https://token.actions.githubusercontent.com \
  --attribute-mapping 'google.subject=assertion.sub,attribute.repository_id=assertion.repository_id' \
  --attribute-condition "assertion.repository_id=='$REPO_ID' && assertion.repository_owner_id=='$OWNER_ID' && assertion.environment=='terraform' && assertion.ref=='refs/heads/main' && assertion.workflow_ref.startsWith('<owner>/<repo>/.github/workflows/terraform.yml@')"
gcloud iam service-accounts add-iam-policy-binding unstick-terraform@$P.iam.gserviceaccount.com --project $P \
  --role roles/iam.workloadIdentityUser \
  --member "principalSet://iam.googleapis.com/projects/$PN/locations/global/workloadIdentityPools/github-terraform/attribute.repository_id/$REPO_ID"
gcloud projects add-iam-policy-binding $P --member serviceAccount:unstick-terraform@$P.iam.gserviceaccount.com --role roles/owner
```

(`repository_id` and `repository_owner_id` are **numbers**. With the names in their place the condition never matches and the login
fails with a permission error. The project number is not the number of the organization the project is in.)

**Owner** on the project is deliberate: Terraform here enables APIs, makes a service account and grants it access to secrets, and anything
that can do that can give itself any role, so a narrower role would only look safer. What protects the project is the condition above
(one repository, one environment, one branch, one workflow file) and your approval of every run. **Do this only in a project you are
willing to give to that workflow**; in a shared or company project, ask its owners first.

On GitHub (Settings > Environments > New environment `terraform`):

- **Required reviewers**: you; **Deployment branches**: only `main`.
- Environment **secrets** `GCP_PROJECT_ID` and `GCP_PROJECT_NUMBER`. Secrets, not variables, on purpose: this repository is public, so its
  Actions logs are too, and GitHub hides a secret's value wherever it would appear (a plan prints project names).
- Optionally the environment **variables** `APNS_KEY_ID`, `APNS_TEAM_ID`, `APNS_TOPIC` (Apple push; none of them is secret).

## Run it

1. Take the digest of the hub image: the summary of a **Publish hub image** run (Actions), `sha256:…`.
2. Actions > **Terraform (proof of concept)** > Run workflow (branch `main`): action `plan`, that digest. Approve the run when GitHub asks.
   The job refuses anything that is not a digest, a package that is not public, and an image this repository's publish workflow did not
   sign; it makes the state bucket the first time; the plan is in the log. Read it: 22 to add on the first run.
3. Run it again with action `apply`.

Or on your own machine, with your own login (`gcloud auth application-default login`), instead of the workflow:

```sh
cp terraform.tfvars.example terraform.tfvars          # fill it in
../bootstrap-state.sh <project-id>                    # the state bucket, once
terraform init -backend-config="bucket=<project-id>-tfstate"
terraform plan -out=tfplan && terraform apply tfplan
```

## Read it back

All outputs are marked sensitive so that an `apply` in public logs does not print them. On your own machine:

```sh
terraform init -backend-config="bucket=<project-id>-tfstate"
terraform output -raw hub_url                      # https://<a-b-c-d>.sslip.io, or your domain
terraform output -raw register_token_command       # prints the command that shows the sign-up invitation code
terraform output -raw ssh                          # a shell on the VM
```

Without Terraform: the address is `gcloud compute addresses describe unstick-poc --region <region> --project <project> --format='value(address)'`,
and the URL is `https://` + that address with the dots turned into dashes + `.sslip.io`.

The **first boot takes three to five minutes** (it installs Docker, pulls three images, and gets the certificate). Watch it:

```sh
gcloud compute instances get-serial-port-output unstick-poc --zone <zone> --project <project> | grep unstick-start
```

It is ready when `curl -fsS https://<host>/readyz` answers `200`. Put the URL in the app as the hub address when you sign up, and the
invitation code in the field for it (the code is the second secret above: `terraform output -raw register_token_command` prints the command that shows it).

## Push

Without the Apple key the hub only **logs** what it would have pushed: no notification reaches the phone (and an ask that demands
delivery is refused). To switch push on:

```sh
gcloud secrets versions add unstick-poc-apns-key --data-file=<path to the production AuthKey_XXXXXXXXXX.p8> --project <project>
gcloud compute ssh unstick-poc --zone <zone> --project <project> --tunnel-through-iap -- sudo /usr/local/sbin/unstick-start
```

with `APNS_KEY_ID`, `APNS_TEAM_ID` and `APNS_TOPIC` set (environment variables of the workflow, or `apns_*` in `terraform.tfvars`) and applied
once. The key is the **production** one (TestFlight and App Store builds); a development build needs the sandbox key. The second command
restarts the three containers (a few seconds without service); it prints `Apple push: on`.

## Day two

- **A new hub version**: run the workflow (`apply`) with the new digest. The VM is **replaced** (three minutes without service): it is
  simpler to trust than a machine edited in place, and the database and the certificates stay on the data disk.
- **Logs and a shell**: `terraform output -raw ssh`, then `sudo docker logs hub`, `sudo docker logs caddy`, `sudo docker ps`.
- **A backup** (there is none by default):
  `sudo docker exec postgres pg_dump -U unstick unstick | gzip > /var/lib/unstick/dump-$(date +%F).sql.gz`, and copy it off the VM.
  A disk snapshot (`gcloud compute disks snapshot unstick-poc-data`) costs cents and is crash-consistent, which Postgres recovers from.
- **Your own domain**: set `domain`, point its A record at `static_ip`, apply (the VM is replaced). Caddy gets the certificate when the record resolves.
- **Rotate the invitation code**: `terraform apply -replace=random_password.register_token`, then run `unstick-start` on the VM (as in "Push").
- **Take it all away**: on your own machine, `terraform destroy`. It deletes the VM, **both disks (the database with them)**, the address and
  the secrets. It leaves the enabled APIs, the state bucket and the login identity (`unstick-terraform`, the pool): delete those by hand if
  you want them gone (`gcloud iam workload-identity-pools delete github-terraform --location global`; a deleted pool's name stays reserved for 30 days).

## What could still go wrong (it has never run)

Nothing here has been planned against the real project, applied, or booted: the checks (`../check.sh`) only validate the Terraform,
lint the script, and keep the names in step. The first run is the first time any of it meets Google, Docker Hub and Let's Encrypt.

- **The login.** The first `plan` in Actions is the first use of the workload identity provider. A `403` or "unable to acquire token"
  means the condition does not match the token: compare it, character by character, with the one above (numeric IDs, the workflow file
  name, the environment name, `refs/heads/main`).
- **Organization policies** of the project (it is in an organization): a policy that forbids external addresses on VMs
  (`constraints/compute.vmExternalIpAccess`), requires other images, or limits regions makes `apply` stop with a message that names the
  constraint. The VM is already shielded and uses OS Login, which the common policies ask for.
- **An API "has not been used" or "is not enabled"** in the first `apply`, a minute after Terraform switched it on: the change has not
  spread yet. Run `apply` again; it carries on where it stopped.
- **The boot.** If `curl https://<host>/readyz` does not answer after ten minutes, read the serial output (above) and `sudo docker ps -a`.
  The likely causes, in order: a port-80 or -443 problem for the certificate (Let's Encrypt must reach the VM), a permission error
  reading a secret (the grant can take a minute; the script retries for one), an image that cannot be pulled, the hub refusing its settings.
- **Memory.** 1 GB with a 2 GB swap file is enough for a handful of people; if the VM crawls, `machine_type = "e2-small"` (roughly $12 a month, not free).
- **Certificates.** Let's Encrypt limits how many it issues for one name per week. Caddy keeps its certificate on the data disk, so
  replacing the VM does not ask for a new one; a `terraform destroy` followed by a new apply does (and gets a new address, so a new name).
- **The free allowance.** If the billing account is already using the free `e2-micro`, this VM is billed; the billing console shows it
  within a day.
