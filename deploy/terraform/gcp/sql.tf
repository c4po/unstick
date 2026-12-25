# One PostgreSQL 17 instance with a private address only (the hub's LISTEN connection goes straight to Postgres: no proxy in between).

# The address range Google allocates the instance's private IP from, and the peering that connects it to our VPC.
resource "google_compute_global_address" "private_services" {
  name          = "unstick-private-services"
  purpose       = "VPC_PEERING"
  address_type  = "INTERNAL"
  address       = split("/", var.private_services_cidr)[0]
  prefix_length = tonumber(split("/", var.private_services_cidr)[1])
  network       = google_compute_network.main.id
}

resource "google_service_networking_connection" "private_services" {
  network                 = google_compute_network.main.id
  service                 = "servicenetworking.googleapis.com"
  reserved_peering_ranges = [google_compute_global_address.private_services.name]

  depends_on = [google_project_service.apis]
}

# Letters and digits only, so that the password goes into the connection URL without escaping.
resource "random_password" "db" {
  length  = 40
  special = false
}

resource "google_sql_database_instance" "main" {
  name             = "unstick-pg"
  region           = var.region
  database_version = "POSTGRES_17"

  # Terraform's guard (see also settings.deletion_protection_enabled, Google's own).
  deletion_protection = true

  settings {
    # MUST be written: since PostgreSQL 16 an instance without an edition is Enterprise Plus, which only offers the db-perf-optimized
    # machine types and costs a good deal more. The dedicated db-custom-* types are Enterprise.
    edition = "ENTERPRISE"
    tier    = var.db_tier

    # One zone, no standby. Failover is a switch (REGIONAL) for later; the price roughly doubles.
    availability_type = "ZONAL"

    disk_type       = "PD_SSD"
    disk_size       = var.db_disk_size_gb
    disk_autoresize = true

    deletion_protection_enabled = true

    location_preference {
      zone = var.zone
    }

    ip_configuration {
      ipv4_enabled    = false
      private_network = google_compute_network.main.id
      # TLS is mandatory. The server certificate comes from Google's own CA, so the hub's URL says sslmode=require (encrypted, no
      # host verification), which is what the private address and the network policy then make safe enough.
      ssl_mode = "ENCRYPTED_ONLY"
    }

    backup_configuration {
      enabled    = true
      start_time = "08:00" # UTC
      location   = var.region

      point_in_time_recovery_enabled = true
      transaction_log_retention_days = var.db_log_retention_days

      backup_retention_settings {
        retention_unit   = "COUNT"
        retained_backups = var.db_backups_retained
      }
    }

    maintenance_window {
      day          = 7 # Sunday
      hour         = 9 # UTC
      update_track = "stable"
    }

    database_flags {
      name  = "max_connections"
      value = tostring(var.db_max_connections)
    }
  }

  # The provider does not see the dependency through the network reference (documented): without this the instance may be created
  # before the peering exists.
  depends_on = [google_service_networking_connection.private_services]
}

resource "google_sql_database" "unstick" {
  name     = "unstick"
  instance = google_sql_database_instance.main.name
}

resource "google_sql_user" "unstick" {
  name     = "unstick"
  instance = google_sql_database_instance.main.name
  password = random_password.db.result
}
