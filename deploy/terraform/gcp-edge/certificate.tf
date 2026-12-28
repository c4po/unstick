# The first apply makes these three, and nothing that needs the hub's service attachment (see load_balancer.tf): the address and the
# certificate have to exist before DNS can be set up, and DNS has to be set up before the certificate can be issued.

# The load balancer's address: Standard network tier, which costs less than Premium and is all a regional load balancer needs. The
# DNS A record for the domain points here (README step 7, after everything else works).
resource "google_compute_address" "hub" {
  name         = "unstick-hub"
  region       = var.region
  address_type = "EXTERNAL"
  network_tier = "STANDARD"

  depends_on = [google_project_service.apis]
}

# Proof of ownership of the domain: one CNAME record that Google checks before it issues the certificate. A REGIONAL certificate
# can only use this per-project kind, and it has to be in the certificate's own region.
resource "google_certificate_manager_dns_authorization" "hub" {
  name     = "unstick-hub"
  location = var.region
  type     = "PER_PROJECT_RECORD"
  domain   = var.domain

  depends_on = [google_project_service.apis]
}

# The certificate itself (Google-managed, renewed by Google). A regional load balancer takes it directly on its HTTPS proxy: the
# certificate maps of the earlier single-project design exist only for global load balancers.
resource "google_certificate_manager_certificate" "hub" {
  name     = "unstick-hub"
  location = var.region

  managed {
    domains            = [var.domain]
    dns_authorizations = [google_certificate_manager_dns_authorization.hub.id]
  }
}
