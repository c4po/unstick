output "static_ip" {
  description = "The load balancer's address: the DNS A record for the domain points here (step 8, after everything else works)."
  value       = google_compute_global_address.ingress.address
}

output "dns_authorization_record" {
  description = "The ONE DNS record that proves to Google that you own the domain, so that it can issue the certificate. Add it any time before the switch: name, type (CNAME) and data."
  value = {
    name = google_certificate_manager_dns_authorization.hub.dns_resource_record[0].name
    type = google_certificate_manager_dns_authorization.hub.dns_resource_record[0].type
    data = google_certificate_manager_dns_authorization.hub.dns_resource_record[0].data
  }
}

output "certificate_map" {
  description = "Chart value gcp.certificateMap."
  value       = google_certificate_manager_certificate_map.hub.name
}

output "address_name" {
  description = "Chart value gcp.addressName."
  value       = google_compute_global_address.ingress.name
}

output "cloud_armor_policy" {
  description = "Chart value gcp.securityPolicy (null when enable_cloud_armor is off)."
  value       = one(google_compute_security_policy.hub[*].name)
}

output "database_private_address_range" {
  description = "The range the database's private IP is in: networkPolicy.postgres.to in deploy/values/prod-gcp.yaml must name it."
  value       = var.private_services_cidr
}

output "database_instance" {
  description = "Cloud SQL instance name (for gcloud sql ... and the point-in-time recovery drill)."
  value       = google_sql_database_instance.main.name
}

output "secrets" {
  description = "Secret Manager secrets: fill apns_key and register_token yourself (README step 4)."
  value       = local.secret_ids
}

output "github_variables" {
  description = "Repository variables the publish and deploy workflows read: set them as in README step 6 (they are names and addresses, not secrets)."
  value = {
    GCP_PROJECT_ID                 = var.project_id
    GCP_REGION                     = var.region
    GKE_CLUSTER                    = google_container_cluster.main.name
    GCP_WORKLOAD_IDENTITY_PROVIDER = google_iam_workload_identity_pool_provider.github.name
    GCP_DEPLOY_SERVICE_ACCOUNT     = google_service_account.deploy.email
    HUB_DOMAIN                     = var.domain
  }
}
