# The VM's own identity. It may read the three secrets above and do nothing else in the project (no project-level role at all).

resource "google_service_account" "vm" {
  account_id   = local.name
  display_name = "Unstick proof of concept (the VM)"

  depends_on = [google_project_service.apis]
}

resource "google_secret_manager_secret_iam_member" "vm_reads_secrets" {
  for_each = local.secret_ids

  secret_id = google_secret_manager_secret.this[each.key].secret_id
  role      = "roles/secretmanager.secretAccessor"
  member    = "serviceAccount:${google_service_account.vm.email}"
}
