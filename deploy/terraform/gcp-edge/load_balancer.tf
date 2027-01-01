# The second apply (var.psc_service_attachment set): the regional external Application Load Balancer, from the public address to the
# hub's service attachment in the workload project:
#
#   client -> forwarding rule (443, Standard tier) -> HTTPS proxy (the certificate) -> URL map -> backend service
#          -> Private Service Connect NEG -> service attachment (workload project) -> internal load balancer -> the hub's pods
#
# The service attachment is made by GKE, from the chart's ServiceAttachment object, so only its name is needed here.

locals {
  load_balancer_enabled = var.psc_service_attachment != ""

  # The attachment as projects/<project>/regions/<region>/serviceAttachments/<name>, whichever form it was given in (the URL that
  # kubectl prints starts with https://www.googleapis.com/compute/<version>/).
  psc_target_service = local.load_balancer_enabled ? regex("projects/.+$", var.psc_service_attachment) : ""
}

resource "google_compute_region_network_endpoint_group" "hub" {
  count = local.load_balancer_enabled ? 1 : 0

  name                  = "unstick-hub"
  region                = var.region
  network_endpoint_type = "PRIVATE_SERVICE_CONNECT"
  psc_target_service    = local.psc_target_service
  network               = google_compute_network.edge.id
  subnetwork            = google_compute_subnetwork.endpoint.id
}

resource "google_compute_region_backend_service" "hub" {
  count = local.load_balancer_enabled ? 1 : 0

  name                  = "unstick-hub"
  region                = var.region
  load_balancing_scheme = "EXTERNAL_MANAGED"
  protocol              = "HTTP"

  # The hub holds a request open up to 50 s (long-poll for the answer); the default of 30 s would cut it. The backend's own idle
  # timeout (hub.idleTimeoutSec in the chart) is longer than the load balancer's fixed 600 s keepalive, as Google requires.
  timeout_sec = 65

  # No health check: a backend service with a Private Service Connect NEG does not support one. What decides whether a node gets
  # traffic is the health check of the internal load balancer that GKE builds in the workload project.

  backend {
    group = google_compute_region_network_endpoint_group.hub[0].id
  }
}

resource "google_compute_region_url_map" "hub" {
  count = local.load_balancer_enabled ? 1 : 0

  name            = "unstick-hub"
  region          = var.region
  default_service = google_compute_region_backend_service.hub[0].id
}

resource "google_compute_region_target_https_proxy" "hub" {
  count = local.load_balancer_enabled ? 1 : 0

  name                             = "unstick-hub"
  region                           = var.region
  url_map                          = google_compute_region_url_map.hub[0].id
  certificate_manager_certificates = [google_certificate_manager_certificate.hub.id]
}

resource "google_compute_forwarding_rule" "hub" {
  count = local.load_balancer_enabled ? 1 : 0

  name                  = "unstick-hub"
  region                = var.region
  load_balancing_scheme = "EXTERNAL_MANAGED"
  network_tier          = "STANDARD"
  ip_protocol           = "TCP"
  port_range            = "443"
  ip_address            = google_compute_address.hub.id
  target                = google_compute_region_target_https_proxy.hub[0].id

  # The network of the proxy-only subnet, which has to exist first (without `network` the rule would look for the default network).
  network    = google_compute_network.edge.id
  depends_on = [google_compute_subnetwork.proxy_only]
}
