locals {
  # Names the chart refers to (deploy/helm/unstick/values-gcp.yaml: gcp.addressName, gcp.certificateMap) and the deploy workflow reads
  # (.github/workflows/deploy-hub.yml). CI fails when they stop agreeing (check.sh), so change them in both places.
  address_name         = "unstick-ip"
  certificate_map_name = "unstick-certs"
  secret_ids = {
    database_url   = "unstick-database-url"
    apns_key       = "unstick-apns-key"
    register_token = "unstick-register-token"
  }

  # The hub's API port (chart value hub.port): the load balancer's health checks and requests arrive on it.
  hub_port = 8080

  # Google's load balancer and health-check source ranges (documented, fixed).
  google_front_end_ranges = ["35.191.0.0/16", "130.211.0.0/22"]

  # How Cloud Monitoring names this instance in the cloudsql_database resource.
  sql_database_id = "${var.project_id}:${google_sql_database_instance.main.name}"
}
