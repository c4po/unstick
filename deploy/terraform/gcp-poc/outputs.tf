# All outputs are marked sensitive: when this runs in GitHub Actions the log of an `apply` is PUBLIC (the repository is), and it prints
# every output that is not sensitive. Read them on your own machine:   terraform output -raw hub_url   (README, "Read it back").

output "hub_url" {
  description = "Where the app and the agents reach the hub."
  value       = "https://${local.host}"
  sensitive   = true
}

output "static_ip" {
  description = "The address of the VM (an A record of your own domain points here)."
  value       = google_compute_address.hub.address
  sensitive   = true
}

output "ssh" {
  description = "How to get a shell on the VM (through Identity-Aware Proxy: no open port 22)."
  value       = "gcloud compute ssh ${google_compute_instance.hub.name} --zone ${var.zone} --project ${var.project_id} --tunnel-through-iap"
  sensitive   = true
}

output "register_token_command" {
  description = "Prints the invitation code the app asks for at sign-up."
  value       = "gcloud secrets versions access latest --secret ${local.secret_ids.register_token} --project ${var.project_id}"
  sensitive   = true
}

output "apns_key_command" {
  description = "Puts the Apple push key in place (then restart the stack, README \"Push\")."
  value       = "gcloud secrets versions add ${local.secret_ids.apns_key} --data-file=<path to the production .p8 key file> --project ${var.project_id}"
  sensitive   = true
}
