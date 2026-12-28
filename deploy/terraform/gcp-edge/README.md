# Unstick on Google Cloud - the public entrance (edge project)

The second of two Terraform roots (the first, [`../gcp`](../gcp/README.md), builds the cluster, the database and everything else, and
holds the step-by-step runbook for both). This one builds, in a project of its own, **only the public entrance** to the hub:

```
client -> forwarding rule (one, port 443, Standard network tier, its own address)
       -> HTTPS proxy (Google-managed certificate) -> URL map -> backend service (timeout 65 s, no health check)
       -> Private Service Connect NEG -> service attachment in the workload project
```

Why a separate project: the workload project may not hold a public address (its billing or policy forbids one), and the entrance should
be billed to whoever is meant to pay for it. The hub's cluster, database and outbound traffic stay in the workload project; **nothing the
hub sends out leaves through this project**, and this project has no VMs, no NAT and no database.

| File | What |
|---|---|
| `apis.tf` | the Google APIs that are switched on (compute, Certificate Manager, monitoring) |
| `network.tf` | a VPC of its own with two subnets: one the Private Service Connect NEG takes its address from, and the **proxy-only** subnet a regional load balancer needs |
| `certificate.tf` | the reserved address (Standard tier), the DNS authorization and the Google-managed **regional** certificate |
| `load_balancer.tf` | the load balancer proper (NEG, backend service, URL map, HTTPS proxy, forwarding rule). Made only when `psc_service_attachment` is set |
| `monitoring.tf` | the email channel, an alert on more than 5% 5xx at the load balancer, and an optional uptime check on `/healthz` |

## Two applies, on purpose

The service attachment that the load balancer connects to is made by GKE when the chart is deployed, and its name is generated, so it
cannot be known beforehand. So:

1. **First apply** (`psc_service_attachment` empty): network, address, DNS authorization, certificate. You then add the DNS CNAME that the
   certificate needs (`terraform output dns_authorization_record`) and wait until the certificate is `ACTIVE`.
2. **Deploy the hub** (workload project): the chart makes the internal load balancer and the `ServiceAttachment`; read its URL
   (`kubectl -n unstick get serviceattachment unstick -o jsonpath='{.status.serviceAttachmentURL}'`).
3. **Second apply** (`psc_service_attachment` set to it): the load balancer. Check `terraform output psc_connection_status`: `ACCEPTED`.
4. Point the domain's A record at `terraform output static_ip`; later set `enable_uptime_check = true` and apply.

Run order, commands and troubleshooting: [`../gcp/README.md`](../gcp/README.md) (steps 3, 4, 10, 11).

## What the documentation says about this setup (and what has not been seen)

Each of these was read from Google's documentation, not observed; the first plan and apply on the real cloud will confirm or correct them.

- A **regional** external Application Load Balancer supports Private Service Connect NEG backends. Such a backend service takes **one**
  NEG, no health check and no session affinity; the NEG's network and subnet must be in the load balancer's region, and the service
  attachment must be in a different VPC than the NEG (it is: another project).
- The backend service's **timeout** (here 65 s) must exceed the longest response: the hub holds a long-poll for up to 50 s.
- A regional load balancer cannot use certificate maps. The certificate is a **regional** Google-managed certificate: its DNS
  authorization must be regional too, of the per-project kind (`PER_PROJECT_RECORD`), and it is attached straight to the HTTPS proxy.
- **Standard** network tier is supported by the regional load balancer: both the address and the forwarding rule must say so.
- The forwarding rule needs the `network` of the proxy-only subnet (without it Terraform looks for a network named `default`).
- `X-Forwarded-For` carries the client's address and the load balancer's, as for the global one: the chart's `hub.trustedProxyHops: 2` is
  unchanged. The Private Service Connect hop adds nothing at HTTP level.
- Cloud CDN is not available on a regional load balancer, and Cloud Armor is **not** set up here (Google's documentation is inconsistent
  about it with a Private Service Connect backend; the earlier single-project design had an optional rate limit, which is gone).
- The alert uses the regional metric `loadbalancing.googleapis.com/https/external/regional/request_count` (resource
  `http_external_regional_lb_rule`, label `response_code_class` = 500 for 5xx).

## Cost

About **$20 a month**: one forwarding rule (about $18 for the first five) plus the address, and data processing (about $0.008 per GiB for the
load balancer and $0.01 per GiB for Private Service Connect; at this hub's traffic, cents). An estimate from list prices, not a quote.
See the cost section of [`../gcp/README.md`](../gcp/README.md) for the total of both projects.

## State

The state bucket is made in THIS project with `deploy/terraform/bootstrap-state.sh <edge-project-id>`, and `terraform init -backend-config="bucket=<edge-project-id>-tfstate"`
uses it (prefix `unstick/gcp-edge`). Nothing secret is in this state.
