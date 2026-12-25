# A VPC of its own (not the default network), private nodes, and one Cloud NAT for what the pods reach on the internet (Apple's push
# servers, the image registry). The nodes have no external address.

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

# The load balancer and its health checks reach the pods from Google's ranges. The GKE controller may add a rule of its own;
# this one makes the path explicit, and only for the hub's port.
resource "google_compute_firewall" "load_balancer_to_pods" {
  name      = "unstick-allow-load-balancer"
  network   = google_compute_network.main.id
  direction = "INGRESS"

  source_ranges = local.google_front_end_ranges

  allow {
    protocol = "tcp"
    ports    = [tostring(local.hub_port)]
  }
}
