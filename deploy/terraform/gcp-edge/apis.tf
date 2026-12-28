# The Google APIs the edge needs. disable_on_destroy = false: taking Terraform's resources away must not switch off an API that
# something else in the project may use.
locals {
  apis = [
    "certificatemanager",
    "compute",
    "monitoring",
  ]
}

resource "google_project_service" "apis" {
  for_each = toset([for api in local.apis : "${api}.googleapis.com"])

  service            = each.value
  disable_on_destroy = false
}
