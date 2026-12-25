# Three secrets in Secret Manager. The deploy workflow copies them into Kubernetes Secrets at deploy time (the pods themselves have no
# Google identity at all). Only the database URL gets a value from Terraform; the other two are empty shells that YOU fill, so that the
# Apple private key and the invitation code never pass through Terraform or its state:
#
#   gcloud secrets versions add unstick-apns-key       --data-file=<path to the production AuthKey .p8>
#   printf '%s' '<the invitation code>' | gcloud secrets versions add unstick-register-token --data-file=-

resource "google_secret_manager_secret" "this" {
  for_each = local.secret_ids

  secret_id = each.value

  replication {
    auto {}
  }

  depends_on = [google_project_service.apis]
}

resource "google_secret_manager_secret_version" "database_url" {
  secret = google_secret_manager_secret.this["database_url"].id

  # In the state in clear text, like the password itself (README: "What is in the state").
  secret_data = "postgres://${google_sql_user.unstick.name}:${random_password.db.result}@${google_sql_database_instance.main.private_ip_address}:5432/${google_sql_database.unstick.name}?sslmode=require"
}
