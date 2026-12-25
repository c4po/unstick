# Alerts by email. The hub's own metrics come from Google Managed Prometheus (the chart's PodMonitoring scrapes the metrics port);
# the load balancer's and the database's come from Google's own metrics, so a hub that is down or silent is still noticed.
#
# After the first apply Google emails a verification link to var.alert_email: the channel sends nothing until it is clicked.

resource "google_monitoring_notification_channel" "email" {
  display_name = "Unstick alerts"
  type         = "email"

  labels = {
    email_address = var.alert_email
  }

  depends_on = [google_project_service.apis]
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
    content   = "The hub does not answer on https://${var.domain}/healthz. Check `kubectl -n unstick get pods`, `kubectl -n unstick describe gateway unstick`, and the certificate state in Certificate Manager."
  }
}

# --- everything else: PromQL conditions (metric names: a Google metric `a.googleapis.com/b/c` is `a_googleapis_com:b_c`)

locals {
  promql_alerts = {
    load-balancer-5xx = {
      title    = "More than 5% of the load balancer's responses are 5xx"
      duration = "600s"
      query    = "sum(rate(loadbalancing_googleapis_com:https_request_count{response_code_class=\"500\"}[5m])) / sum(rate(loadbalancing_googleapis_com:https_request_count[5m])) > 0.05"
      help     = "The hub (or nothing behind the load balancer) is failing requests. Check the pods' logs and `kubectl -n unstick get pods`. With very little traffic a few failures are a big share: look at the absolute numbers before acting."
    }
    retention-stale = {
      title    = "The retention job has not succeeded for a day"
      duration = "3600s"
      query    = "(time() - max(unstick_retention_last_success_timestamp_seconds) > 86400) or absent(unstick_retention_last_success_timestamp_seconds)"
      help     = "Old data is not being deleted, which the privacy policy promises. Look for `retention failed` in the hub's logs. The metric is absent until the first pass after a start, which takes about 30 seconds."
    }
    push-failures = {
      title    = "More than half of the push notifications fail"
      duration = "600s"
      query    = "sum(increase(unstick_push_total{result=\"failed\"}[30m])) / sum(increase(unstick_push_total[30m])) > 0.5 and sum(increase(unstick_push_total[30m])) >= 5"
      help     = "Apple (or our credentials for it) is rejecting pushes. Check the `push failed` lines in the hub's logs: an expired or wrong APNs key, a revoked key, or Apple's service."
    }
    ask-stuck = {
      title    = "An ask has been waiting longer than the longest lifetime allows"
      duration = "600s"
      # HUB_MAX_TTL is 24 h (86400 s); an ask older than 25 h should have been expired by the scheduler.
      query = "max(unstick_oldest_pending_ask_age_seconds) > 90000"
      help  = "The scheduler is not expiring asks. Look for `tick error` in the hub's logs and at unstick_scheduler_errors_total."
    }
    listener-down = {
      title    = "A hub replica lost its wake-up listener"
      duration = "600s"
      query    = "min(unstick_listener_up) < 1"
      help     = "Answers on one replica no longer wake long-polls on the others at once (they fall back to polling every few seconds). The replica reconnects by itself; if this stays, restart it."
    }
    db-pool-saturated = {
      title    = "A hub replica uses more than 90% of its database connections"
      duration = "600s"
      query    = "sum by (pod) (unstick_db_pool_connections{state=\"acquired\"}) / sum by (pod) (unstick_db_pool_connections{state=\"max\"}) > 0.9"
      help     = "Requests are queueing for a database connection. Raise hub.dbMaxConns in the chart values (and check the database's max_connections), or find the slow query."
    }
    cloudsql-cpu = {
      title    = "The database's CPU is above 80%"
      duration = "900s"
      query    = "max(cloudsql_googleapis_com:database_cpu_utilization{database_id=\"${local.sql_database_id}\"}) > 0.8"
      help     = "Look at slow queries (Query insights is off: turn it on if needed) or move to a bigger machine type (variable db_tier)."
    }
    cloudsql-disk = {
      title    = "The database's disk is above 80% full"
      duration = "900s"
      query    = "max(cloudsql_googleapis_com:database_disk_utilization{database_id=\"${local.sql_database_id}\"}) > 0.8"
      help     = "The disk grows by itself but never shrinks. Check that the retention job runs (it is the only thing that deletes data)."
    }
    cloudsql-connections = {
      title    = "The database has more than 80% of its connections open"
      duration = "600s"
      query    = "sum(cloudsql_googleapis_com:database_postgresql_num_backends{database_id=\"${local.sql_database_id}\"}) > ${floor(var.db_max_connections * 0.8)}"
      help     = "Replicas x (dbMaxConns + 1), plus a migration, is close to max_connections (variable db_max_connections)."
    }
  }
}

resource "google_monitoring_alert_policy" "promql" {
  for_each = local.promql_alerts

  display_name = "Unstick: ${each.value.title}"
  combiner     = "OR"

  conditions {
    display_name = each.value.title

    condition_prometheus_query_language {
      query               = each.value.query
      duration            = each.value.duration
      evaluation_interval = "60s"

      # The metrics do not exist yet when this is created (the hub is not deployed, the load balancer is not there): do not ask Google
      # to find them first.
      disable_metric_validation = true
    }
  }

  notification_channels = [google_monitoring_notification_channel.email.id]

  documentation {
    mime_type = "text/markdown"
    content   = each.value.help
  }
}
