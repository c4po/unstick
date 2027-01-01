variable "project_id" {
  description = "The project everything is made in. Yours: it is never written into this repository (terraform.tfvars is not tracked; the workflow takes it from a secret of the terraform environment)."
  type        = string

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{4,28}[a-z0-9]$", var.project_id))
    error_message = "project_id is a Google Cloud project ID (6-30 characters: lower-case letters, digits, hyphens)."
  }
}

variable "region" {
  description = "Where the VM, its disk and its address live. The Compute Engine Always Free allowance (one e2-micro, 30 GB of standard disk) exists only in us-west1, us-central1 and us-east1."
  type        = string
  default     = "us-central1"
}

variable "zone" {
  description = "The zone of the VM and its data disk (it must be in the region)."
  type        = string
  default     = "us-central1-a"

  validation {
    condition     = startswith(var.zone, "${var.region}-")
    error_message = "zone must be a zone of the region (for example us-central1-a in us-central1)."
  }
}

variable "machine_type" {
  description = "e2-micro is the one that is free (1 GB of memory: enough for the hub, Postgres and Caddy with a swap file, not for more)."
  type        = string
  default     = "e2-micro"
}

variable "boot_disk_gb" {
  description = "Boot disk (standard persistent disk). Boot plus data disk must stay within 30 GB to stay within the Always Free allowance."
  type        = number
  default     = 10

  validation {
    condition     = var.boot_disk_gb >= 10 && var.boot_disk_gb <= 30
    error_message = "boot_disk_gb is 10 to 30."
  }
}

variable "data_disk_gb" {
  description = "The disk that holds the database and the TLS certificates; it survives replacing the VM."
  type        = number
  default     = 20

  validation {
    condition     = var.data_disk_gb >= 10 && var.data_disk_gb <= 200
    error_message = "data_disk_gb is 10 to 200."
  }
}

variable "subnet_cidr" {
  description = "Address range of the one subnet (a new network of its own; nothing else in the project is touched)."
  type        = string
  default     = "10.230.0.0/28"

  validation {
    condition     = can(cidrhost(var.subnet_cidr, 0))
    error_message = "subnet_cidr is a CIDR range such as 10.230.0.0/28."
  }
}

variable "hub_image_repository" {
  description = "The hub image, without tag or digest (the package is public)."
  type        = string
  default     = "ghcr.io/c4po/unstick/hub"
}

variable "hub_image_digest" {
  description = "The digest of the hub image to run (the publish workflow prints it). A digest, not a tag: a tag can be moved. Changing it replaces the VM (the database and the certificates stay on the data disk)."
  type        = string

  validation {
    condition     = can(regex("^sha256:[a-f0-9]{64}$", var.hub_image_digest))
    error_message = "hub_image_digest looks like sha256:<64 hex digits>."
  }
}

variable "domain" {
  description = "The host name of the hub. Empty: a free name made from the address, <a-b-c-d>.sslip.io, which resolves to that address and is enough for a certificate. A domain of yours: point its A record at the address (the static_ip output) and Caddy gets the certificate as soon as the record is there."
  type        = string
  default     = ""

  validation {
    condition     = var.domain == "" || can(regex("^([a-z0-9]([a-z0-9-]*[a-z0-9])?\\.)+[a-z]{2,}$", var.domain))
    error_message = "domain is a lower-case host name such as hub.example.com, or empty."
  }
}

variable "apns_key_id" {
  description = "Apple push: the id of the .p8 key (not a secret). Empty = the hub only logs what it would have pushed. The key itself goes into the Secret Manager secret unstick-poc-apns-key (README), never through Terraform."
  type        = string
  default     = ""
}

variable "apns_team_id" {
  description = "Apple push: the team id (not a secret)."
  type        = string
  default     = ""
}

variable "apns_topic" {
  description = "Apple push: the app's bundle id (not a secret)."
  type        = string
  default     = ""

  validation {
    condition     = (var.apns_key_id == "") == (var.apns_team_id == "") && (var.apns_team_id == "") == (var.apns_topic == "")
    error_message = "Set all three of apns_key_id, apns_team_id and apns_topic, or none."
  }
}
