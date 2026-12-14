resource "hpe_morpheus_cluster" "example_hks" {
  name        = "hks-cluster"
  description = "An HKS cluster on existing machines"
  cloud_id    = 1
  group_id    = 1

  # A Manual HKS layout without an API load balancer.
  layout_id = 162

  config_hks = {
    pod_cidr     = "172.20.0.0/16"
    service_cidr = "172.30.0.0/16"

    # Set true only for Hybrid layouts that support offline installation.
    image_server_enabled = false

    # Existing machines, reached over SSH. Workers can be added or removed in place.
    manual = {
      # Exactly one master, or three for a non-Hybrid HA layout.
      master_hosts = ["192.0.2.11"]
      worker_hosts = ["192.0.2.21", "192.0.2.22", "192.0.2.23"]
    }
  }

  server = {
    service_plan_id = 1 # A Manual service plan.
    ssh_username    = "ubuntu"
    ssh_key_pair_id = 1 # Or set ssh_password_wo instead.
  }

  timeouts = {
    create = "90m"
    update = "90m"
  }
}
