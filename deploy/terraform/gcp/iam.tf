# How the deploy workflow gets into the cluster: GitHub proves who it is with a short-lived OIDC token, Google exchanges it for a short
# token of one service account. There is no key to store, leak or rotate.
#
# The condition below is the real lock. A job gets credentials only when its token says: this repository (by numeric ID, so a deleted
# and re-created name does not count), this owner, the "production" environment, the main branch, and this workflow file (so no other
# workflow on main that names the environment gets them either).

resource "google_service_account" "deploy" {
  account_id   = "unstick-deploy"
  display_name = "Unstick deploy (GitHub Actions)"

  depends_on = [google_project_service.apis]
}

resource "google_iam_workload_identity_pool" "github" {
  workload_identity_pool_id = "github"
  display_name              = "GitHub Actions"

  depends_on = [google_project_service.apis]
}

locals {
  deploy_conditions = concat(
    [
      "assertion.repository_id == '${var.github_repository_id}'",
      "assertion.repository_owner_id == '${var.github_repository_owner_id}'",
      "assertion.environment == '${var.deploy_environment}'",
      var.deploy_ref == ""
      ? "assertion.workflow_ref.startsWith('${var.github_repository}/.github/workflows/deploy-hub.yml@')"
      : "assertion.workflow_ref == '${var.github_repository}/.github/workflows/deploy-hub.yml@${var.deploy_ref}'",
    ],
    var.deploy_ref == "" ? [] : ["assertion.ref == '${var.deploy_ref}'"],
  )
}

resource "google_iam_workload_identity_pool_provider" "github" {
  workload_identity_pool_id          = google_iam_workload_identity_pool.github.workload_identity_pool_id
  workload_identity_pool_provider_id = "github"
  display_name                       = "GitHub OIDC"

  attribute_mapping = {
    "google.subject"                = "assertion.sub"
    "attribute.repository_id"       = "assertion.repository_id"
    "attribute.repository_owner_id" = "assertion.repository_owner_id"
    "attribute.environment"         = "assertion.environment"
    "attribute.ref"                 = "assertion.ref"
  }

  attribute_condition = join(" && ", local.deploy_conditions)

  oidc {
    issuer_uri = "https://token.actions.githubusercontent.com"
  }
}

# Anyone the provider admits (see the condition) may act as the deploy service account, and nobody else.
resource "google_service_account_iam_member" "deploy_from_github" {
  service_account_id = google_service_account.deploy.name
  role               = "roles/iam.workloadIdentityUser"
  member             = "principalSet://iam.googleapis.com/${google_iam_workload_identity_pool.github.name}/attribute.repository_id/${var.github_repository_id}"
}

# What the deploy account may do: use the Kubernetes API of the cluster (helm, kubectl) and look the cluster up to get its address.
# Nothing that edits the project's resources.
resource "google_project_iam_member" "deploy_kubernetes" {
  for_each = toset(["roles/container.developer", "roles/container.clusterViewer"])

  project = var.project_id
  role    = each.value
  member  = "serviceAccount:${google_service_account.deploy.email}"
}

# ... and read the three secrets it copies into the cluster, each one on its own. Two roles: reading the value (secretAccessor), and
# looking up which version is the latest (viewer: metadata only, it cannot read a value), because the deploy puts the version numbers
# on the pods.
locals {
  deploy_secret_roles = {
    for pair in setproduct(keys(local.secret_ids), ["roles/secretmanager.secretAccessor", "roles/secretmanager.viewer"]) :
    "${pair[0]}/${pair[1]}" => { secret = pair[0], role = pair[1] }
  }
}

resource "google_secret_manager_secret_iam_member" "deploy_reads_secrets" {
  for_each = local.deploy_secret_roles

  secret_id = google_secret_manager_secret.this[each.value.secret].id
  role      = each.value.role
  member    = "serviceAccount:${google_service_account.deploy.email}"
}
