terraform {
  required_version = ">= 1.11"

  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "~> 8.12"
    }
  }

  # The state lives in a bucket in THIS project, made by ../bootstrap-state.sh <this project> (Terraform cannot make the bucket its
  # own state is in). The bucket name is not written here: terraform init -backend-config="bucket=<project>-tfstate"
  backend "gcs" {
    prefix = "unstick/gcp-edge"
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
