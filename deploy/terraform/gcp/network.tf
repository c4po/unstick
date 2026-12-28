# A VPC of its own (not the default network), private nodes, and one Cloud NAT for what the pods reach on the internet (Apple's push
# servers, the image registry). The nodes have no external address, and nothing in this project has a public one: the way in is a
# Private Service Connect service attachment (below), published to the edge project's load balancer.

resource "google_compute_network" "main" {
  name                    = "unstick"
  auto_create_subnetworks = false

  depends_on = [google_project_service.apis]
}

resource "google_compute_subnetwork" "nodes" {
  name          = "unstick-nodes"
  region        = var.region
  network       = google_compute_network.main.id
  ip_cidr_range = var.subnet_cidr

  # Nodes without an external address still reach Google's own APIs (logging, monitoring, system images) this way.
  private_ip_google_access = true

  secondary_ip_range {
    range_name    = "pods"
    ip_cidr_range = var.pods_cidr
  }
  secondary_ip_range {
    range_name    = "services"
    ip_cidr_range = var.services_cidr
  }
}

resource "google_compute_router" "main" {
  name    = "unstick"
  region  = var.region
  network = google_compute_network.main.id
}

resource "google_compute_router_nat" "main" {
  name                               = "unstick"
  region                             = var.region
  router                             = google_compute_router.main.name
  nat_ip_allocate_option             = "AUTO_ONLY"
  source_subnetwork_ip_ranges_to_nat = "ALL_SUBNETWORKS_ALL_IP_RANGES"

  log_config {
    enable = true
    filter = "ERRORS_ONLY"
  }
}

# The subnet a Private Service Connect service attachment takes its source addresses from: every connection from the edge project's
# load balancer reaches the hub from an address in this range (the TCP peer the hub sees; the client's own address is in
# X-Forwarded-For). It is not for VMs or pods. The service attachment itself is created by GKE, from the chart's ServiceAttachment
# object (deploy/helm/unstick/values-gcp.yaml), which names this subnet (gcp.pscNatSubnet); Terraform cannot create it because GKE
# generates the name of the internal load balancer's forwarding rule that it points at.
resource "google_compute_subnetwork" "psc_nat" {
  name          = local.psc_nat_subnet_name
  region        = var.region
  network       = google_compute_network.main.id
  ip_cidr_range = var.psc_nat_cidr
  purpose       = "PRIVATE_SERVICE_CONNECT"
}
