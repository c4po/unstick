# Alerts by email about the public side: the load balancer's responses and (optionally) an outside probe. What runs behind it (the
# hub, the database) is watched from the workload project: deploy/terraform/gcp.
#
# After the first apply Google emails a verification link to var.alert_email: the channel sends nothing until it is clicked.

resource "google_monitoring_notification_channel" "email" {
  display_name = "Unstick edge alerts"
  type         = "email"

  labels = {
    email_address = var.alert_email
  }

  depends_on = [google_project_service.apis]
}

# More than 5% of the responses are 5xx: either the hub fails requests, or the load balancer cannot reach it (a 502 or 503 comes from
# the load balancer itself). The metric exists only for the regional external load balancer: its Google name
# loadbalancing.googleapis.com/https/external/regional/request_count is written loadbalancing_googleapis_com:https_external_regional_request_count.
resource "google_monitoring_alert_policy" "load_balancer_5xx" {
  display_name = "Unstick: more than 5% of the load balancer's responses are 5xx"
  combiner     = "OR"

  conditions {
    display_name = "More than 5% of the load balancer's responses are 5xx"

    condition_prometheus_query_language {
      query               = "sum(rate(loadbalancing_googleapis_com:https_external_regional_request_count{response_code_class=\"500\"}[5m])) / sum(rate(loadbalancing_googleapis_com:https_external_regional_request_count[5m])) > 0.05"
      duration            = "600s"
      evaluation_interval = "60s"

      # The metric does not exist before the first request: do not ask Google to find it first.
      disable_metric_validation = true
    }
  }

  notification_channels = [google_monitoring_notification_channel.email.id]

  documentation {
    mime_type = "text/markdown"
    content   = "The hub (or the path to it) is failing requests. A 502/503 is the load balancer unable to reach the hub: check that the service attachment accepts this project (`kubectl -n unstick get serviceattachment`) and that the pods are ready (`kubectl -n unstick get pods`). With very little traffic a few failures are a big share: look at the absolute numbers before acting."
  }
}

# --- the hub seen from outside (var.enable_uptime_check: turn it on once DNS points at the load balancer)

resource "google_monitoring_uptime_check_config" "hub" {
  count = var.enable_uptime_check ? 1 : 0

  display_name = "unstick /healthz"
  period       = "60s"
  timeout      = "10s"

  http_check {
    path           = "/healthz"
    port           = 443
    use_ssl        = true
    validate_ssl   = true
    request_method = "GET"
  }

  monitored_resource {
    type = "uptime_url"
    labels = {
      project_id = var.project_id
      host       = var.domain
    }
  }

  depends_on = [google_project_service.apis]
}

resource "google_monitoring_alert_policy" "uptime" {
  count = var.enable_uptime_check ? 1 : 0

  display_name = "Unstick: /healthz does not answer"
  combiner     = "OR"

  conditions {
    display_name = "The check fails from two or more locations for 5 minutes"

    condition_threshold {
      filter = "metric.type=\"monitoring.googleapis.com/uptime_check/check_passed\" AND metric.label.check_id=\"${google_monitoring_uptime_check_config.hub[0].uptime_check_id}\" AND resource.type=\"uptime_url\""

      comparison      = "COMPARISON_GT"
      threshold_value = 1
      duration        = "300s"

      aggregations {
        alignment_period     = "300s"
        per_series_aligner   = "ALIGN_NEXT_OLDER"
        cross_series_reducer = "REDUCE_COUNT_FALSE"
        group_by_fields      = ["resource.label.*"]
      }

      trigger {
        count = 1
      }
    }
  }

  notification_channels = [google_monitoring_notification_channel.email.id]

  documentation {
    mime_type = "text/markdown"
    content   = "The hub does not answer on https://${var.domain}/healthz. Check the certificate state in Certificate Manager and the load balancer here, the service attachment's connection (`gcloud compute service-attachments describe`, in the workload project) and `kubectl -n unstick get pods,svc,serviceattachment`."
  }
}
