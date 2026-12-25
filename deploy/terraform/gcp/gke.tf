# One regional Autopilot cluster: Google runs the nodes, the pods are billed by what they request. Autopilot is on Dataplane V2,
# so the chart's NetworkPolicy is enforced (it cannot be turned off).

# The nodes run as a service account of their own with only what GKE needs, not the project's default (which is an editor).
resource "google_service_account" "nodes" {
  account_id   = "unstick-gke-nodes"
  display_name = "Unstick GKE nodes"

  depends_on = [google_project_service.apis]
}

resource "google_project_iam_member" "nodes" {
  project = var.project_id
  role    = "roles/container.defaultNodeServiceAccount"
  member  = "serviceAccount:${google_service_account.nodes.email}"
}

resource "google_container_cluster" "main" {
  name             = "unstick"
  location         = var.region
  enable_autopilot = true

  # Terraform's own guard against deleting the cluster: to remove it, set this to false and apply, then destroy.
  deletion_protection = true

  network    = google_compute_network.main.id
  subnetwork = google_compute_subnetwork.nodes.id

  ip_allocation_policy {
    cluster_secondary_range_name  = "pods"
    services_secondary_range_name = "services"
  }

  # Nodes get no external address. The control plane keeps its public endpoint: it is protected by IAM and Kubernetes RBAC, and the
  # deploy workflow runs on GitHub's runners, whose addresses are not fixed (so no address allow-list).
  private_cluster_config {
    enable_private_nodes    = true
    enable_private_endpoint = false
  }

  cluster_autoscaling {
    auto_provisioning_defaults {
      service_account = google_service_account.nodes.email
      oauth_scopes    = ["https://www.googleapis.com/auth/cloud-platform"]
    }
  }

  # The Gateway API controller: it turns the chart's Gateway into the global external Application Load Balancer.
  gateway_api_config {
    channel = "CHANNEL_STANDARD"
  }

  release_channel {
    channel = "REGULAR"
  }

  # Upgrades happen in this window (UTC, four hours from the start time).
  maintenance_policy {
    daily_maintenance_window {
      start_time = "09:00"
    }
  }

  # Google Managed Prometheus: on by default in Autopilot; written down so that it is not lost. The chart's PodMonitoring feeds it.
  monitoring_config {
    managed_prometheus {
      enabled = true
    }
  }

  depends_on = [
    google_project_iam_member.nodes,
    google_compute_router_nat.main,
  ]
}
