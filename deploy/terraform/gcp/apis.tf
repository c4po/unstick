# The Google APIs everything below needs. disable_on_destroy = false: taking Terraform's resources away must not switch off an API
# that something else in the project may use.
locals {
  apis = [
    "certificatemanager",
    "cloudresourcemanager",
    "compute",
    "container",
    "iam",
    "iamcredentials",
    "logging",
    "monitoring",
    "secretmanager",
    "servicenetworking",
    "sqladmin",
    "sts",
  ]
}

resource "google_project_service" "apis" {
  for_each = toset([for api in local.apis : "${api}.googleapis.com"])

  service            = each.value
  disable_on_destroy = false
}
