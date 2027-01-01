# A network of its own, so that nothing of what already exists in the project (its default network and its firewall rules included) is
# used or changed. Two ways in: the web (80 and 443, for Caddy) and SSH, only through Identity-Aware Proxy (no port 22 on the internet).

resource "google_compute_network" "poc" {
  name                    = local.name
  auto_create_subnetworks = false

  depends_on = [google_project_service.apis]
}

resource "google_compute_subnetwork" "poc" {
  name          = local.name
  region        = var.region
  network       = google_compute_network.poc.id
  ip_cidr_range = var.subnet_cidr
}

resource "google_compute_firewall" "web" {
  name      = "${local.name}-web"
  network   = google_compute_network.poc.name
  direction = "INGRESS"

  allow {
    protocol = "tcp"
    ports    = ["80", "443"]
  }

  source_ranges = ["0.0.0.0/0"]
  target_tags   = [local.name]
}

# 35.235.240.0/20 is where Identity-Aware Proxy connects from:  gcloud compute ssh <vm> --tunnel-through-iap
resource "google_compute_firewall" "iap_ssh" {
  name      = "${local.name}-iap-ssh"
  network   = google_compute_network.poc.name
  direction = "INGRESS"

  allow {
    protocol = "tcp"
    ports    = ["22"]
  }

  source_ranges = ["35.235.240.0/20"]
  target_tags   = [local.name]
}
