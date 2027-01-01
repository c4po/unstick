# A VPC of its own, with the two subnets a regional external load balancer that reaches its backend through Private Service Connect
# needs. Nothing runs in it: no VMs, no NAT, no outbound traffic of the hub (that leaves through the workload project's Cloud NAT).

resource "google_compute_network" "edge" {
  name                    = "unstick-edge"
  auto_create_subnetworks = false

  depends_on = [google_project_service.apis]
}

# The Private Service Connect NEG takes one address (a /32) from this subnet: the load balancer's side of the connection to the
# hub's service attachment.
resource "google_compute_subnetwork" "endpoint" {
  name          = "unstick-edge-endpoint"
  region        = var.region
  network       = google_compute_network.edge.id
  ip_cidr_range = var.endpoint_subnet_cidr
}

# The addresses the load balancer's Envoy proxies connect to the backend from. A regional external Application Load Balancer cannot
# be created without one in its region and network.
resource "google_compute_subnetwork" "proxy_only" {
  name          = "unstick-edge-proxy-only"
  region        = var.region
  network       = google_compute_network.edge.id
  ip_cidr_range = var.proxy_only_cidr
  purpose       = "REGIONAL_MANAGED_PROXY"
  role          = "ACTIVE"
}
