output "static_ip" {
  description = "The load balancer's address: the DNS A record for the domain points here (README step 7, after everything else works)."
  value       = google_compute_address.hub.address
}

output "dns_authorization_record" {
  description = "The ONE DNS record that proves to Google that you own the domain, so that it can issue the certificate. Add it any time before the second apply: name, type (CNAME) and data."
  value = {
    name = google_certificate_manager_dns_authorization.hub.dns_resource_record[0].name
    type = google_certificate_manager_dns_authorization.hub.dns_resource_record[0].type
    data = google_certificate_manager_dns_authorization.hub.dns_resource_record[0].data
  }
}

output "certificate" {
  description = "The certificate's name (gcloud certificate-manager certificates describe NAME --location=REGION): it has to be ACTIVE before the second apply."
  value       = google_certificate_manager_certificate.hub.name
}

output "psc_connection_status" {
  description = "State of the load balancer's connection to the hub's service attachment (null before the second apply). ACCEPTED is what you want; PENDING means the attachment does not accept this project (its consumerAllowList)."
  value       = try(one(google_compute_region_network_endpoint_group.hub[*].psc_data[0].psc_connection_status), null)
}

output "github_variables" {
  description = "Repository variables the deploy workflow reads, as in README step 4 of deploy/terraform/gcp (they are names and addresses, not secrets). EDGE_PROJECT_ID is printed by that root."
  value = {
    HUB_DOMAIN  = var.domain
    HUB_EDGE_IP = google_compute_address.hub.address
  }
}
