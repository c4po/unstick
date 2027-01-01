# One VM runs everything: Postgres 17, the hub, and Caddy (which gets the TLS certificate and forwards to the hub). The database and the
# certificates live on a disk of their own, so the VM can be thrown away and made again without losing either.
#
# What runs on the VM is in startup.sh (Compute Engine runs it as root at every boot; it is read as it is, not templated, so that it
# can be linted and read in one piece). It is given its settings through the instance's metadata, below.

locals {
  name = "unstick-poc"

  # The free name <a-b-c-d>.sslip.io resolves to a-b-c-d: enough for a Let's Encrypt certificate without owning a domain.
  host = var.domain != "" ? var.domain : "${replace(google_compute_address.hub.address, ".", "-")}.sslip.io"

  vm_metadata = merge(
    {
      enable-oslogin       = "TRUE" # SSH with your Google identity (IAM), not with keys stored in the project
      unstick-project      = var.project_id
      unstick-host         = local.host
      unstick-hub-image    = "${var.hub_image_repository}@${var.hub_image_digest}"
      unstick-secret-db    = local.secret_ids.db_password
      unstick-secret-token = local.secret_ids.register_token
      unstick-secret-apns  = local.secret_ids.apns_key
    },
    var.apns_key_id == "" ? {} : {
      unstick-apns-key-id  = var.apns_key_id
      unstick-apns-team-id = var.apns_team_id
      unstick-apns-topic   = var.apns_topic
    },
  )
}

# The address does not change when the VM is replaced: the URL (and the certificate, which is for this name) stays.
resource "google_compute_address" "hub" {
  name         = local.name
  region       = var.region
  address_type = "EXTERNAL"

  depends_on = [google_project_service.apis]
}

resource "google_compute_disk" "data" {
  name = "${local.name}-data"
  zone = var.zone
  type = "pd-standard" # the Always Free allowance is for standard disks; the default (balanced) is not free
  size = var.data_disk_gb

  depends_on = [google_project_service.apis]
}

# A change to the script or to any of its settings (a new image digest, say) is a new VM: it installs everything again from nothing
# (two or three minutes), which is simpler to trust than a machine that has been edited in place. The data disk is detached and
# attached to the new one.
resource "terraform_data" "vm_config" {
  input = sha256(jsonencode({
    script   = filesha256("${path.module}/startup.sh")
    metadata = local.vm_metadata
  }))
}

resource "google_compute_instance" "hub" {
  name                      = local.name
  machine_type              = var.machine_type
  zone                      = var.zone
  tags                      = [local.name]
  allow_stopping_for_update = true

  boot_disk {
    initialize_params {
      image = "debian-cloud/debian-12"
      size  = var.boot_disk_gb
      type  = "pd-standard"
    }
  }

  # Shows up in the VM as /dev/disk/by-id/google-unstick-data
  attached_disk {
    source      = google_compute_disk.data.self_link
    device_name = "unstick-data"
  }

  network_interface {
    subnetwork = google_compute_subnetwork.poc.id

    access_config {
      nat_ip = google_compute_address.hub.address
    }
  }

  service_account {
    email  = google_service_account.vm.email
    scopes = ["cloud-platform"] # what it may do is decided by IAM (iam.tf), not by the scope
  }

  shielded_instance_config {
    enable_secure_boot          = true
    enable_vtpm                 = true
    enable_integrity_monitoring = true
  }

  metadata                = local.vm_metadata
  metadata_startup_script = file("${path.module}/startup.sh")

  lifecycle {
    replace_triggered_by = [terraform_data.vm_config]
  }

  depends_on = [
    google_secret_manager_secret_version.db_password,
    google_secret_manager_secret_version.register_token,
    google_secret_manager_secret_iam_member.vm_reads_secrets,
    google_compute_firewall.web,
  ]
}
