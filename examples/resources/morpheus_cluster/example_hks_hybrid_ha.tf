resource "hpe_morpheus_cluster" "example_hks" {
  name        = "hks-hybrid-ha"
  description = "An HKS Hybrid HA cluster on existing machines"
  cloud_id    = 1
  group_id    = 1

  # This fully populated example uses a Manual HKS Hybrid HA layout.
  # Other Manual layouts need the adjustments described below.
  layout_id = 146

  config_hks = {
    pod_cidr     = "172.20.0.0/16"
    service_cidr = "172.30.0.0/16"
    create_user  = false

    # Optional Docker registry integration. Omit when not needed.
    cluster_repo_account_id = 1

    # Hybrid layouts only: act as an image server for an air-gapped bootstrap.
    # Omit this setting on non-Hybrid layouts.
    image_server_enabled = true

    # Required for Hybrid HA layouts. Omit the entire block for other layouts,
    # including non-Hybrid HA layouts, which do not take a load balancer.
    load_balancer = {
      # Without load_balancer_id, Morpheus creates a load balancer of the built-in
      # type_id ("-4", kube-vip, the default) with the cluster; with it, the API
      # virtual server is created on that existing load balancer.
      load_balancer_id = 1
      # The API endpoint's address: exactly one of vip_address and vip_pool_id.
      # With a pool, Morpheus leases the address from it.
      vip_address = "192.0.2.10"
      # vip_pool_id = 1
    }

    # Existing machines, reached over SSH. Workers can be added or removed in place.
    manual = {
      # Exactly three masters for HA layouts; exactly one for other layouts.
      master_hosts = ["192.0.2.11", "192.0.2.12", "192.0.2.13"]
      worker_hosts = ["192.0.2.21"]
    }
  }

  server = {
    service_plan_id = 1 # A Manual service plan.
    ssh_username    = "ubuntu"
    ssh_key_pair_id = 1 # Or set ssh_password_wo instead.
    ssh_port        = 22

    management_net_interface = "eth0"
    data_device              = "/dev/sdb"
    lvm_enabled              = false
    software_raid_enabled    = false
    visibility               = "private"
  }

  timeouts = {
    create = "90m"
    update = "90m"
    delete = "45m"
  }
}
