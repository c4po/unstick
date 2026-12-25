terraform {
  # 1.11 is where write-only attributes (password_wo, secret_data_wo) arrived: not used yet, but the first thing to adopt when the
  # state should stop holding the database password (see README, "What is in the state").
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

  # The state lives in a bucket made by bootstrap-state.sh (Terraform cannot make the bucket its own state is in). The bucket name is
  # not written here: terraform init -backend-config="bucket=<project>-tfstate"   (README, step 2).
  backend "gcs" {
    prefix = "unstick/gcp"
  }
}

provider "google" {
  project = var.project_id
  region  = var.region

  # You run this with your own login (application-default credentials). Several Google APIs (Monitoring, Certificate Manager, ...) then
  # bill and rate-limit the request to the gcloud client's own project and refuse it unless a quota project is named: this names ours.
  user_project_override = true
  billing_project       = var.project_id
}
