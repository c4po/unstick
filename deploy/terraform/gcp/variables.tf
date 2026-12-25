variable "project_id" {
  description = "The GCP project everything is created in. You create it (and link billing) yourself; Terraform only builds inside it."
  type        = string
}

variable "region" {
  description = "Region of the cluster, the database and the network. The price estimate in the design is for us-central1."
  type        = string
  default     = "us-central1"
}

variable "zone" {
  description = "Zone of the database (it is not highly available: one zone). Must be in the region."
  type        = string
  default     = "us-central1-a"

  validation {
    condition     = startswith(var.zone, "${var.region}-")
    error_message = "zone must be a zone of the region, for example us-central1-a for us-central1."
  }
}

variable "domain" {
  description = "The host name the hub is served at, for example hub.example.com. Its certificate is issued by Google after you add the DNS record in the output dns_authorization_record."
  type        = string
}

variable "alert_email" {
  description = "Where the alerts are sent. Google emails a verification link to this address once; the channel works after you click it."
  type        = string
}

# --- deployment identity (GitHub Actions -> Google Cloud, no long-lived key)

variable "github_repository" {
  description = "The repository allowed to deploy, as owner/name. Used to pin the workflow FILE (the numeric IDs below pin the repository itself)."
  type        = string

  validation {
    condition     = can(regex("^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$", var.github_repository))
    error_message = "github_repository is owner/name."
  }
}

variable "github_repository_id" {
  description = "Numeric ID of the repository allowed to deploy:  gh api repos/OWNER/REPO --jq .id . Numbers, not the name: a deleted-and-recreated name is a different repository."
  type        = string

  validation {
    condition     = can(regex("^[0-9]+$", var.github_repository_id))
    error_message = "github_repository_id is the numeric repository ID."
  }
}

variable "github_repository_owner_id" {
  description = "Numeric ID of the repository's owner (user or organization):  gh api repos/OWNER/REPO --jq .owner.id"
  type        = string

  validation {
    condition     = can(regex("^[0-9]+$", var.github_repository_owner_id))
    error_message = "github_repository_owner_id is the numeric owner ID."
  }
}

variable "deploy_environment" {
  description = "The GitHub environment the deploy job runs in. Only a job in this environment can get deploy credentials."
  type        = string
  default     = "production"
}

variable "deploy_ref" {
  description = "The git ref the deploy workflow must run from. The default keeps a branch (a pull request of yours, or someone else's with write access) from getting deploy credentials by editing the workflow. Empty = any ref."
  type        = string
  default     = "refs/heads/main"
}

# --- database

variable "db_tier" {
  description = "Cloud SQL machine type. db-custom-1-3840 (1 vCPU, 3.75 GB) is the smallest dedicated one; the shared-core types are outside Google's SLA and documented as not for production."
  type        = string
  default     = "db-custom-1-3840"
}

variable "db_disk_size_gb" {
  description = "Initial SSD size; it grows by itself (it never shrinks)."
  type        = number
  default     = 10
}

variable "db_backups_retained" {
  description = "How many daily backups are kept. The privacy policy says backups outlive an account deletion by at most 14 days: keep this at 14 or change the policy."
  type        = number
  default     = 14

  validation {
    condition     = var.db_backups_retained >= 1 && var.db_backups_retained <= 365
    error_message = "db_backups_retained is 1..365."
  }
}

variable "db_log_retention_days" {
  description = "How many days of transaction logs are kept for point-in-time recovery (7 is the most the Enterprise edition allows)."
  type        = number
  default     = 7

  validation {
    condition     = var.db_log_retention_days >= 1 && var.db_log_retention_days <= 7
    error_message = "db_log_retention_days is 1..7 on the Enterprise edition."
  }
}

variable "db_max_connections" {
  description = "max_connections of the database, set explicitly so that the connection alert has a known limit. Replicas x (HUB_DB_MAX_CONNS + 1) plus a migration must stay below it."
  type        = number
  default     = 100
}

# --- network (private ranges; change only if they clash with something you peer with)

variable "subnet_cidr" {
  description = "Nodes."
  type        = string
  default     = "10.10.0.0/22"
}

variable "pods_cidr" {
  description = "Pods (secondary range of the subnet)."
  type        = string
  default     = "10.20.0.0/18"
}

variable "services_cidr" {
  description = "Cluster Services (secondary range of the subnet)."
  type        = string
  default     = "10.30.0.0/22"
}

variable "private_services_cidr" {
  description = "The range Cloud SQL's private IP is allocated from. deploy/values/prod-gcp.yaml names the same range in the hub's network policy (CI checks that the two agree), so change both."
  type        = string
  default     = "10.40.0.0/20"
}

# --- options

variable "enable_cloud_armor" {
  description = "Make a Cloud Armor policy that rate-limits per client IP, to be attached to the backend (chart value gcp.securityPolicy). Off by default: sign-up needs an invitation code and the hub limits per IP itself. About $6 a month and more."
  type        = bool
  default     = false
}

variable "cloud_armor_requests_per_minute" {
  description = "Per client IP, when enable_cloud_armor is on. A long-poll is one request per 50 s, so a normal agent makes about 1."
  type        = number
  default     = 600
}

variable "enable_uptime_check" {
  description = "Probe https://<domain>/healthz from outside and alert when it fails. Turn it on AFTER the DNS record points at the load balancer, or it alerts from the first minute."
  type        = bool
  default     = false
}
