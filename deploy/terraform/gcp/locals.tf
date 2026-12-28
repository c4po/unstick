locals {
  # A name the chart refers to (deploy/helm/unstick/values-gcp.yaml: gcp.pscNatSubnet). CI fails when the two stop agreeing
  # (check.sh), so change them together.
  psc_nat_subnet_name = "unstick-psc-nat"
  secret_ids = {
    database_url   = "unstick-database-url"
    apns_key       = "unstick-apns-key"
    register_token = "unstick-register-token"
  }

  # How Cloud Monitoring names this instance in the cloudsql_database resource.
  sql_database_id = "${var.project_id}:${google_sql_database_instance.main.name}"
}
