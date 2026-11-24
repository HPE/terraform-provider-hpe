# Sync the cloud now and wait for the sync, rather than waiting for the
# periodic one — after an instance was changed outside Terraform, say:
#   terraform apply -invoke=action.hpe_morpheus_cloud_refresh.sync
action "hpe_morpheus_cloud_refresh" "sync" {
  config {
    cloud_id = hpe_morpheus_cloud.example.id
    timeout  = "15m"
  }
}

# Queue the daily inventory job instead of the standard refresh; the
# action returns once it is queued.
action "hpe_morpheus_cloud_refresh" "daily" {
  config {
    cloud_id = hpe_morpheus_cloud.example.id
    mode     = "daily"
  }
}

# Rebuild last month's invoices.
action "hpe_morpheus_cloud_refresh" "costing" {
  config {
    cloud_id = hpe_morpheus_cloud.example.id
    mode     = "costing"
    period   = "202510"
    rebuild  = true
  }
}
