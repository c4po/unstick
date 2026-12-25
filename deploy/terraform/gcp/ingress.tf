# What the Gateway in the chart points at: a reserved global address, and a certificate map. Google issues and renews the certificate;
# it needs ONE DNS record from you to prove the domain is yours (output dns_authorization_record). That record can be added before the
# hub's own address record, so the certificate is ready on the day you switch.

resource "google_compute_global_address" "ingress" {
  name = local.address_name

  depends_on = [google_project_service.apis]
}

resource "google_certificate_manager_dns_authorization" "hub" {
  name   = "unstick-dns-authorization"
  domain = var.domain

  depends_on = [google_project_service.apis]
}

resource "google_certificate_manager_certificate" "hub" {
  name = "unstick-certificate"

  # The default scope is the one for a global external Application Load Balancer (EDGE_CACHE is for Media CDN).
  managed {
    domains            = [var.domain]
    dns_authorizations = [google_certificate_manager_dns_authorization.hub.id]
  }
}

resource "google_certificate_manager_certificate_map" "hub" {
  name = local.certificate_map_name

  depends_on = [google_project_service.apis]
}

resource "google_certificate_manager_certificate_map_entry" "hub" {
  name         = "unstick-entry"
  map          = google_certificate_manager_certificate_map.hub.name
  hostname     = var.domain
  certificates = [google_certificate_manager_certificate.hub.id]
}

# Optional (var.enable_cloud_armor): rate limit per client IP in front of the hub. Attach it with the chart value gcp.securityPolicy.
resource "google_compute_security_policy" "hub" {
  count = var.enable_cloud_armor ? 1 : 0

  name        = "unstick-armor"
  description = "Rate limit per client IP in front of the Unstick hub"

  rule {
    action      = "throttle"
    priority    = 1000
    description = "At most ${var.cloud_armor_requests_per_minute} requests a minute per client IP"

    match {
      versioned_expr = "SRC_IPS_V1"
      config {
        src_ip_ranges = ["*"]
      }
    }

    rate_limit_options {
      conform_action = "allow"
      exceed_action  = "deny(429)"
      enforce_on_key = "IP"

      rate_limit_threshold {
        count        = var.cloud_armor_requests_per_minute
        interval_sec = 60
      }
    }
  }

  rule {
    action      = "allow"
    priority    = 2147483647
    description = "Default: allow"

    match {
      versioned_expr = "SRC_IPS_V1"
      config {
        src_ip_ranges = ["*"]
      }
    }
  }

  depends_on = [google_project_service.apis]
}
