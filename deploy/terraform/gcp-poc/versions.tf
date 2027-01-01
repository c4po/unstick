terraform {
  required_version = ">= 1.11"

  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "~> 8.12"
    }
    random = {
      source  = "hashicorp/random"
      version = "~> 3.9"
    }
  }

  # The state lives in a bucket made by ../bootstrap-state.sh (Terraform cannot make the bucket its own state is in). The bucket name
  # is not written here: terraform init -backend-config="bucket=<project>-tfstate"
  backend "gcs" {
    prefix = "unstick/gcp-poc"
  }
}

provider "google" {
  project = var.project_id
  region  = var.region
  zone    = var.zone

  # Several Google APIs (Secret Manager, Service Usage, ...) bill and rate-limit a request to the caller's own project unless a quota
  # project is named, which fails for a service account reached through workload identity federation. This names ours.
  user_project_override = true
  billing_project       = var.project_id
}
