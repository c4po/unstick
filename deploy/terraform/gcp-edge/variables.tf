variable "project_id" {
  description = "The EDGE project (\"project A\"): it holds only the public load balancer, its address and certificate, and the alerts about them. It must already exist and be linked to the billing account that should pay for the load balancer. The cluster and the database are in another project (deploy/terraform/gcp)."
  type        = string
}

variable "region" {
  description = "Region of the load balancer. It must be the region of the hub's cluster (var.region in deploy/terraform/gcp): a Private Service Connect service attachment is regional."
  type        = string
  default     = "us-central1"
}

variable "domain" {
  description = "The host name the hub is served at, for example hub.example.com. Its certificate is issued by Google after you add the DNS record in the output dns_authorization_record."
  type        = string
}

variable "alert_email" {
  description = "Where the alerts are sent. Google emails a verification link to this address once; the channel works after you click it."
  type        = string
}

variable "psc_service_attachment" {
  description = "The hub's Private Service Connect service attachment in the workload project, as projects/<project>/regions/<region>/serviceAttachments/<name> (the full https://www.googleapis.com/compute/.../ URL that kubectl prints is accepted too). It exists only after the first deploy of the chart (the deploy workflow prints it), so it is empty on the first apply: that makes the address and the certificate, and nothing that needs the attachment. Fill it in and apply again to make the load balancer."
  type        = string
  default     = ""

  validation {
    condition     = var.psc_service_attachment == "" || can(regex("^(https://www\\.googleapis\\.com/compute/[a-z0-9]+/)?projects/[a-z][a-z0-9:.-]+/regions/[a-z0-9-]+/serviceAttachments/[a-z]([a-z0-9-]*[a-z0-9])?$", var.psc_service_attachment))
    error_message = "psc_service_attachment is projects/<project>/regions/<region>/serviceAttachments/<name>, or empty until the chart has been deployed."
  }
}

# --- network (private ranges in this project's own VPC; they never meet the workload project's, so there is nothing to keep apart)

variable "endpoint_subnet_cidr" {
  description = "The subnet the Private Service Connect NEG takes its connection address from."
  type        = string
  default     = "10.0.0.0/27"
}

variable "proxy_only_cidr" {
  description = "The proxy-only subnet the regional load balancer's Envoy proxies run in (one per region and network). A /23 is what Google recommends; the address space costs nothing."
  type        = string
  default     = "10.250.0.0/23"
}

# --- options

variable "enable_uptime_check" {
  description = "Probe https://<domain>/healthz from outside and alert when it fails. Turn it on AFTER the DNS record points at the load balancer, or it alerts from the first minute."
  type        = bool
  default     = false
}
