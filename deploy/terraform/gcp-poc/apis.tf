# The Google APIs this needs. disable_on_destroy = false: taking Terraform's resources away must not switch off an API that something
# else in the project (which is shared with other things) may use.
locals {
  apis = [
    "compute",
    "iap",
    "secretmanager",
  ]
}

resource "google_project_service" "apis" {
  for_each = toset([for api in local.apis : "${api}.googleapis.com"])

  service            = each.value
  disable_on_destroy = false
}
