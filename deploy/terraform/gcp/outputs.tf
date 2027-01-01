output "psc_nat_subnet" {
  description = "Chart value gcp.pscNatSubnet: the subnet the chart's ServiceAttachment takes its source addresses from."
  value       = google_compute_subnetwork.psc_nat.name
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
  description = "Repository variables the publish and deploy workflows read: set them as in README step 6 (they are names and addresses, not secrets). The edge root (deploy/terraform/gcp-edge) prints the rest: HUB_DOMAIN and HUB_EDGE_IP."
  value = {
    GCP_PROJECT_ID                 = var.project_id
    GCP_REGION                     = var.region
    GKE_CLUSTER                    = google_container_cluster.main.name
    GCP_WORKLOAD_IDENTITY_PROVIDER = google_iam_workload_identity_pool_provider.github.name
    GCP_DEPLOY_SERVICE_ACCOUNT     = google_service_account.deploy.email
    EDGE_PROJECT_ID                = var.edge_project_id
  }
}
