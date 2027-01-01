# Three secrets in Secret Manager; the VM reads them at boot (its service account may read these three and nothing else).
#
#   db_password     made by Terraform (it is in the state in clear text, like every generated password).
#   register_token  made by Terraform: the invitation code the app asks for at sign-up. Read it with
#                     gcloud secrets versions access latest --secret unstick-poc-register-token --project <project>
#   apns_key        an empty shell that YOU fill, so that the Apple private key never passes through Terraform or its state:
#                     gcloud secrets versions add unstick-poc-apns-key --data-file=<path to the production AuthKey .p8> --project <project>
#                   then restart the stack:  gcloud compute ssh unstick-poc --tunnel-through-iap --project <project> -- sudo /usr/local/sbin/unstick-start
#                   (README, "Push").

locals {
  secret_ids = {
    db_password    = "${local.name}-db-password"
    register_token = "${local.name}-register-token"
    apns_key       = "${local.name}-apns-key"
  }
}

resource "google_secret_manager_secret" "this" {
  for_each = local.secret_ids

  secret_id = each.value

  replication {
    auto {}
  }

  depends_on = [google_project_service.apis]
}

# URL-safe on purpose (no special characters): the password goes into a connection URL.
resource "random_password" "db" {
  length  = 32
  special = false
}

resource "random_password" "register_token" {
  length  = 24
  special = false
}

resource "google_secret_manager_secret_version" "db_password" {
  secret      = google_secret_manager_secret.this["db_password"].id
  secret_data = random_password.db.result
}

resource "google_secret_manager_secret_version" "register_token" {
  secret      = google_secret_manager_secret.this["register_token"].id
  secret_data = random_password.register_token.result
}
