---
page_title: "hpe_morpheus_cluster Resource - terraform-provider-hpe"
subcategory: "Morpheus"
description: |-
  
---
# hpe_morpheus_cluster (Resource)



The `hpe_morpheus_cluster` resource is used to provision and manage various cluster types in HPE Morpheus.

-> Currently HVM clusters, HPE Kubernetes Service (HKS) clusters on existing machines, and the registration of existing Kubernetes clusters are supported.  We have static `config` schemas for the following:<br>
&nbsp;&nbsp;&nbsp;&nbsp;- HVM: `config_hvm`<br>
&nbsp;&nbsp;&nbsp;&nbsp;- HPE Kubernetes Service (HKS) on existing machines: `config_hks`<br>
&nbsp;&nbsp;&nbsp;&nbsp;- External Kubernetes: `config_external_kubernetes`<br>

## HVM Cluster

The `hvm_config` static config block can be used to provision a HVM cluster:

```terraform
resource "hpe_morpheus_cluster" "example_hvm" {
  name        = "TestCluster"
  description = "A test HVM cluster"
  cloud_id    = 1
  group_id    = 1
  layout_id   = 2

  labels = [
    "terraform",
    "example",
  ]

  config_hvm = {
    create_user       = false
    dynamic_placement = false
    cpu_arch          = "x86_64"
    cpu_model         = "host-model"
    power_policy      = "balanced"

    # HVM 2.0 network configuration. Only honoured when the selected cluster
    # layout has clusterVersion 2.0 or greater; otherwise Morpheus silently
    # drops these fields.
    virt_switch_name = "vSwitch0"
    dns1             = "8.8.8.8"
    dns2             = "8.8.4.4"
    dns3             = "1.1.1.1"
    search_domain    = "example.com"
    ntp1             = "0.pool.ntp.org"
    ntp2             = "1.pool.ntp.org"
    proxy            = "http://proxy.example.com:3128"
    no_proxy         = "localhost,127.0.0.1,.example.com"
  }

  server = {
    service_plan_id = 1

    ssh_port                 = 22
    ssh_username             = "user"
    ssh_key_pair_id          = 1
    management_net_interface = "eth0"

    ssh_hosts = [
      {
        name = "host1"
        ip   = "10.0.0.1"
      },
      {
        name = "host2"
        ip   = "10.0.0.2"
      },
      {
        name = "host3"
        ip   = "10.0.0.3"
      }
    ]

    visibility = "private"

    tags = [
      {
        name  = "source"
        value = "terraform"
      },
      {
        name  = "environment"
        value = "example"
      },
    ]
  }
}
```

!> **Set `config_hvm.overlay_interface_name` on HVM 1.x layouts.** It names the host network
interface used for the overlay (VXLAN) Open vSwitch bridge, for example `ens193`. Morpheus treats it
as optional — the overlay bridge is created only when it is set, and Morpheus recommends it whenever
overlay networks will be used — and HVM 2.0 (virtual switch) layouts do not use it at all. However,
on Morpheus 9.0.x with an HVM 1.x layout, omitting it makes every host fail to build at the
"HVM Host Build OVS Interface" step (`build-ovs.py` exits with `KeyError: None`), so set it until the
appliance fix is available. The provider does not make it required, because the API does not.

~> **Terraform 1.14 caveat.** Terraform 1.14 silently ignores unknown attribute names nested inside a single-nested attribute such as `config_hvm`. A misspelled field name (for example `dns_1` instead of `dns1`) passes `terraform validate` and `terraform plan` without any error or warning on affected CLI versions, so the intended value is quietly dropped and the cluster is built without it. Double-check the spelling of `config_hvm` fields against the schema below. (See also the provider README.)

## HKS Cluster

The `config_hks` static config block provisions an HPE Kubernetes Service (HKS) cluster. The `manual`
block installs HKS over SSH onto machines that already exist, using an HKS layout with the **Manual**
provision type and a Manual service plan.

The layout selected with `layout_id` decides what the cluster needs. The provider reads it at plan time
and again before creating the cluster:

| Layout | `master_hosts` | `worker_hosts` | `load_balancer` | `image_server_enabled` |
|--------|----------------|----------------|-----------------|------------------------|
| HKS Kubernetes _x_ Cluster | exactly 1 | at least 3 | not allowed | not allowed |
| HKS Kubernetes _x_ HA Cluster | exactly 3 | at least 3 | not allowed | not allowed |
| HKS Kubernetes _x_ Hybrid Cluster | exactly 1 | at least 1 | not allowed | allowed |
| HKS Kubernetes _x_ Hybrid HA Cluster | exactly 3 | at least 1 | **required** | allowed |

Morpheus holds a cluster to the layout's worker count — the number its own form asks for: it creates the
cluster only with that many workers and does not remove a worker from a cluster that has no more than
that. More can be added at any time; the provider checks the count at plan time. A machine can be listed
only once, as a master or a worker. SSH access uses `server.ssh_username` with either
`server.ssh_key_pair_id` or `server.ssh_password_wo`; the same credentials are used for every host.
`server.ssh_hosts` is not used: hosts are listed by role in `config_hks.manual`.

-> Use an **ed25519** key pair for the machines. The appliance's SSH client signs with an RSA key using
SHA-1 (`ssh-rsa`), which Ubuntu 24.04 refuses by default, and the install then fails with *Auth fail for
methods 'publickey,password'*.

```terraform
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
```

A Hybrid HA cluster, with an API load balancer and the image server for an air-gapped bootstrap:

```terraform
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
```

-> Deleting an HKS cluster keeps its machines: they existed before the cluster and are not removed.

## External Kubernetes cluster

The `config_external_kubernetes` static config block registers a Kubernetes cluster that already exists
(for example one built outside Morpheus) with the appliance, using a layout of provision type
`external` such as "External Kubernetes 1.33" and the matching "Default External" service plan:

```terraform
# The credentials never reach the plan or the state: they are write-only
# attributes. Read them from a secret store or an ephemeral resource.
variable "k8s_api_token" {
  type      = string
  sensitive = true
  ephemeral = true
}

data "hpe_morpheus_cluster_layout" "external" {
  name = "External Kubernetes 1.33"
}

data "hpe_morpheus_service_plan" "external" {
  name                = "Default External"
  provision_type_code = "external"
}

resource "hpe_morpheus_cluster" "example_external_kubernetes" {
  name        = "my-k8s"
  description = "An existing Kubernetes cluster registered with Morpheus"
  cloud_id    = 1
  group_id    = 1
  layout_id   = data.hpe_morpheus_cluster_layout.external.id

  config_external_kubernetes = {
    api_url      = "https://10.0.0.5:6443"
    api_token_wo = var.k8s_api_token
  }

  server = {
    service_plan_id = data.hpe_morpheus_service_plan.external.id
  }
}
```

The credentials Morpheus uses to reach the cluster — the bearer token `api_token_wo` and/or the
kubeconfig `service_access_wo` (at least one is required) — are **write-only**: they need
Terraform 1.11 / OpenTofu 1.11 or later, are sent only when the cluster is registered, and never
enter Terraform state or plan output. Credentials echoed by the appliance are only digested for
drift detection, never copied into state. Import restores the API URL, not the credentials.

!> Credentials supplied through the generic resource `config` map still enter state as configured;
use the typed write-only block for external registrations. The cluster data source withholds
credential keys returned by the appliance, and resource imports do not copy credentials into state.
Previously imported generic state may still contain credentials and emits a warning on refresh;
re-import using the typed block to remove them from current state. Historical state versions are
not sanitized.

~> Morpheus cannot change a registered cluster's endpoint or credentials. A change to any
`config_external_kubernetes` attribute therefore plans a **replacement** of the registration. A
credential changed outside Terraform (in the UI or by another tool) is reported as a warning on the
next plan; the provider compares a digest of the appliance's value, never the value itself.

-> Destroying a `config_external_kubernetes` cluster only **unregisters** it from the appliance
(`removeResources=off`): the Kubernetes cluster and the workloads running on it are left untouched.

## Generic Cluster Config using the Dynamic Config

The cluster `config` block can be used to pass an arbitrary cluster server configuration to Morpheus. The values in the provider `config` block map to `server.config` in the Morpheus API payload. The values in `config` are interpreted literally - they can be thought of like a JSON blob - so if you wish to provide certain configuration options, they must be in the exact format that the API expects. For example, `create_user` in the static block would become `createUser` if provided using the dynamic `config`.

When using the dynamic `config` block, the `cluster_type_code` attribute must be provided.

-> It is only recommended to use the dynamic `config` block if you need to provision a cluster of a certain type that the provider does not yet support via static `config` blocks. Not all functionality that a static `config` block would provide is guaranteed when using the dynamic `config` block. If a static `config` type exists for the type of cluster you wish to provision, it is recommended that you use the static `config` instead of the dynamic `config`.

Below is an example of provisioning a HVM cluster using the dynamic `config` block. Note the casing of the parameters in `config`:

```terraform
resource "hpe_morpheus_cluster" "example_generic_hvm" {
  name              = "TestCluster"
  description       = "A HVM cluster created with a dynamic config"
  cloud_id          = 1
  group_id          = 1
  layout_id         = 2
  cluster_type_code = "mvm-cluster"

  labels = [
    "terraform",
    "example",
  ]

  config = {
    createUser           = false
    cpuArch              = "x86_64"
    cpuModel             = "host-model"
    dynamicPlacementMode = "off"
    powerPolicy          = "balanced"
  }

  server = {
    service_plan_id = 1

    ssh_port                 = 22
    ssh_username             = "user"
    ssh_key_pair_id          = 1
    management_net_interface = "eth0"

    ssh_hosts = [
      {
        name = "host1"
        ip   = "10.0.0.1"
      },
      {
        name = "host2"
        ip   = "10.0.0.2"
      },
      {
        name = "host3"
        ip   = "10.0.0.3"
      }
    ]

    visibility = "private"

    tags = [
      {
        name  = "source"
        value = "terraform"
      },
      {
        name  = "environment"
        value = "example"
      },
    ]
  }
}
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `cloud_id` (Number) The Cloud ID to provision the host into
- `group_id` (Number) The Group ID to provision the cluster into
- `layout_id` (Number) The Layout ID for the host type(s) that will be provisioned for the cluster
- `name` (String) Name of the cluster to be created
- `server` (Attributes) Configuration options for the cluster's workers. (see [below for nested schema](#nestedatt--server))

### Optional

- `cluster_type_code` (String) Code of type of cluster to be created. Automatically set to the appropriate code by the provider when using a static config.
- `config` (Dynamic) Generic cluster configuration, for cluster types without a typed block; kept in state as configured. On import the appliance's configuration is adopted, less any credential it carries (an External Kubernetes cluster's `apiToken` and `serviceAccess`, `serviceToken`, `kubeToken`, `kubeConfig`, `joinCommand`, and any key whose name ends in `token`, `password`, `passwd`, `secret`, `passphrase`, `privateKey`, `kubeconfig` or `serviceAccess`), so no credential reaches state. A cluster imported before this was so keeps what it imported until it is removed from state and imported again, and the resource warns while a credential key remains. Credentials written here by the configuration itself are stored like any other value; a typed block with write-only attributes is the way to supply them.
- `config_external_kubernetes` (Attributes) Credentials of an existing Kubernetes cluster to register with Morpheus as an external Kubernetes
cluster (type `external-kubernetes-cluster`). Mutually exclusive with `config` and `config_hvm`; use a
layout of provision type `external`. Morpheus has no update for these credentials, so a change to any
of them replaces the registration (the external cluster itself is never touched). Deleting the
resource unregisters the cluster from Morpheus and leaves it running. (see [below for nested schema](#nestedatt--config_external_kubernetes))
- `config_hks` (Attributes) Configuration for an HPE Kubernetes Service (HKS) cluster. Set exactly one node source block (currently manual). Node counts, HA mode, and which options apply are read from the layout selected with layout_id. Mutually exclusive with config and config_hvm. Changing manual.worker_hosts adds or removes workers in place; any other change — the masters, the CIDRs, the load balancer, the other settings — destroys and recreates the cluster. (see [below for nested schema](#nestedatt--config_hks))
- `config_hvm` (Attributes) Configuration for HVM cluster servers (see [below for nested schema](#nestedatt--config_hvm))
- `description` (String) Description of the cluster to be created
- `host_profile_id` (Number) ID of the host profile to attach to the cluster's hosts. Applied via the dedicated cluster host-profile attach/detach endpoints, not the cluster create body.
- `labels` (Set of String) Array of strings (keywords).
- `remove_unmanaged_nodes` (Boolean) Whether a node that is in the cluster on the appliance but not in the configuration is removed on apply. Off by default: such a node is left in place, listed in `config_hks.manual.worker_hosts_all`, and named by a warning on every plan while it is there. On, the configured set is the whole membership, and the node is drained and removed from the cluster on the next apply; an apply that would both add and remove workers is then refused, because a configured host reporting a different address would look like one of each, so add first and remove in a later apply. Applies to the cluster types whose members this resource manages: HKS clusters on Manual layouts (`config_hks.manual.worker_hosts`).
- `timeouts` (Attributes) (see [below for nested schema](#nestedatt--timeouts))
- `workflow_id` (Number) Optional Workflow Id desired to be run

### Read-Only

- `cpu_placement_mode` (String) Cluster CPU placement mode
- `id` (Number) The ID of the cluster
- `service_url` (String)
- `uuid` (String)
- `write_only_revision` (Number) The time, in seconds since the Unix epoch, at which a write-only value (server.ssh_password_wo) was last
sent to Morpheus. Changes whenever the cluster is created; not configurable.

<a id="nestedatt--server"></a>
### Nested Schema for `server`

Optional:

- `data_device` (String)
- `hostname` (String) Hostname for server host
- `lvm_enabled` (Boolean) Whether to put the cluster hosts' data volume on LVM.
- `management_net_interface` (String) The primary management interface name to establish a management bridge (i.e. eth0,ens192,bond0,etc)
- `name` (String) Name to be used for host(s) created in the cluster
- `network_domain` (String) Network domain
- `network_interfaces` (Attributes Set) The networkInterfaces parameter is for network configuration.

The Options API /api/options/zoneNetworkOptions can be used to see which options are available.

It should be passed as an array of Objects with the following attributes (see [below for nested schema](#nestedatt--server--network_interfaces))
- `security_groups` (Set of String) Key for security group configuration.
- `service_plan_id` (Number) ID of the cluster server service plan.
- `software_raid_enabled` (Boolean) Whether to enable software RAID on the cluster hosts. Used by HKS clusters on Manual layouts.
- `ssh_hosts` (Attributes Set) Array of Host IPs and Names. This is used in conjunction with sshUsername and sshPassword/sshKeyPair to add existing hosts such as with HPE VM clusters. (see [below for nested schema](#nestedatt--server--ssh_hosts))
- `ssh_key_pair_id` (Number) SSH Key Pair ID.
- `ssh_password_wo` (String, Sensitive, [Write-only](https://developer.hashicorp.com/terraform/language/resources/ephemeral#write-only-arguments)) SSH password (Write Only)
- `ssh_password_wo_version` (Number, Deprecated) Deprecated. Changes to server.ssh_password_wo are detected automatically; this attribute is
no longer needed and will be removed in the 2.6 release. The SSH password cannot be changed
after the cluster is created, so a change replaces the cluster.
- `ssh_port` (Number) The port which the worker's SSH server is listening on.
- `ssh_username` (String) SSH Username
- `tags` (Attributes Set) Metadata tags, Array of objects having a name and value. (see [below for nested schema](#nestedatt--server--tags))
- `user_group_id` (Number) User Group ID for server host
- `visibility` (String) Visibility for server host
- `volumes` (Attributes Set) The (optional) volumes parameter is for LV configuration, can create additional LVs at provision It should be passed as an array of Objects (see [below for nested schema](#nestedatt--server--volumes))

<a id="nestedatt--server--network_interfaces"></a>
### Nested Schema for `server.network_interfaces`

Required:

- `network_id` (Number) The ID of the network.

Optional:

- `ip_mode` (String) The mode for determining ip address. Can be 'static', 'dhcp' or empty string.


<a id="nestedatt--server--ssh_hosts"></a>
### Nested Schema for `server.ssh_hosts`

Required:

- `ip` (String) Host IP
- `name` (String) Host Name


<a id="nestedatt--server--tags"></a>
### Nested Schema for `server.tags`

Optional:

- `name` (String)
- `value` (String)


<a id="nestedatt--server--volumes"></a>
### Nested Schema for `server.volumes`

Optional:

- `datastore_auto_selection` (String) Auto selection can be specified as auto or autoCluster (for clusters).
- `datastore_id` (Number) The ID of the specific datastore.
- `name` (String) Name/type of the LV being created
- `root_volume` (Boolean) If set to false then a non-root LV will be created
- `size` (Number) Size of the LV to be created in GBs

Default is from the service plan
- `size_id` (String) Can be used to select pre-existing LV choices from Morpheus
- `storage_type_id` (Number) Identifier for LV type

Read-Only:

- `id` (Number) The id for the LV configuration being created



<a id="nestedatt--config_external_kubernetes"></a>
### Nested Schema for `config_external_kubernetes`

Required:

- `api_url` (String) URL of the Kubernetes API server, for example `https://10.0.0.5:6443` (Morpheus `apiUrl`).

Optional:

- `api_token_wo` (String, Sensitive, [Write-only](https://developer.hashicorp.com/terraform/language/resources/ephemeral#write-only-arguments)) Bearer token of a service account Morpheus uses to manage the cluster (Morpheus `apiToken`).
Write-only: never stored in state; a change is detected through a digest and replaces the
registration. At least one of `api_token_wo` and `service_access_wo` is required.
- `service_access_wo` (String, Sensitive, [Write-only](https://developer.hashicorp.com/terraform/language/resources/ephemeral#write-only-arguments)) Kubeconfig granting Morpheus access to the cluster (Morpheus `serviceAccess`). Write-only: never
stored in state; a change is detected through a digest and replaces the registration.


<a id="nestedatt--config_hks"></a>
### Nested Schema for `config_hks`

Required:

- `manual` (Attributes) Deploy HKS onto existing (pre-provisioned) machines over SSH. Requires a layout with the Manual provision type. SSH access, LVM, software RAID, and the data device are set on server. (see [below for nested schema](#nestedatt--config_hks--manual))

Optional:

- `cluster_repo_account_id` (Number) The ID of the Docker registry integration used by the cluster.
- `create_user` (Boolean) Whether to create a user on the nodes. When omitted, sends createUser as null to Morpheus.
- `image_server_enabled` (Boolean) Whether the cluster acts as an image server for an air-gapped bootstrap. Only allowed on layouts that support offline installation (the HKS Hybrid layouts). Defaults to false.
- `load_balancer` (Attributes) Kubernetes API load balancer. Required when the layout takes a load balancer (the HKS Hybrid HA layouts) and not allowed otherwise. Uses TCP port 6443 with backend port 6443. (see [below for nested schema](#nestedatt--config_hks--load_balancer))
- `pod_cidr` (String) The cluster pod CIDR. Defaults to 172.20.0.0/16.
- `service_cidr` (String) The cluster service CIDR. Defaults to 172.30.0.0/16.

<a id="nestedatt--config_hks--manual"></a>
### Nested Schema for `config_hks.manual`

Required:

- `master_hosts` (Set of String) IP addresses of the existing master hosts. The count must match the layout: 1, or 3 for HA layouts.
- `worker_hosts` (Set of String) IP addresses of the existing worker hosts Terraform manages. At least the layout's worker count is required (3 for the standard and HA layouts, 1 for the Hybrid ones): Morpheus creates a cluster with that many and does not remove a worker below it. A host added here is added to the cluster in place; a host removed from here is drained and removed from the cluster; a host that disappears from the cluster is re-added. A worker the appliance has that is not listed here is left alone and reported in `worker_hosts_all` unless `remove_unmanaged_nodes` is set.

Read-Only:

- `worker_hosts_all` (Set of String) Every worker the appliance reports in the cluster, by IP address, whether or not it is in `worker_hosts`. Read from the appliance on every refresh and after every apply.


<a id="nestedatt--config_hks--load_balancer"></a>
### Nested Schema for `config_hks.load_balancer`

Optional:

- `load_balancer_id` (Number) The ID of an existing Morpheus load balancer to create the Kubernetes API virtual server on. When omitted, Morpheus creates a load balancer of the built-in `type_id` with the cluster.
- `type_id` (String) The built-in load balancer type Morpheus creates a load balancer of, with the cluster, when `load_balancer_id` is not set: `-4` (kube-vip, the default, used by the HKS Hybrid HA layouts), `-3` (Azure) or `-2` (Amazon ELB). Not used when `load_balancer_id` is set.
- `vip_address` (String) The virtual IP address of the Kubernetes API endpoint. Exactly one of `vip_address` and `vip_pool_id` is set: with a pool, Morpheus leases the endpoint's address from it.
- `vip_pool_id` (Number) The ID of the network pool (not a VM compute resource pool) Morpheus leases the Kubernetes API endpoint's address from. Exactly one of `vip_address` and `vip_pool_id` is set; the leased address is shown by the load balancer in Morpheus.



<a id="nestedatt--config_hvm"></a>
### Nested Schema for `config_hvm`

Required:

- `cpu_arch` (String)
- `cpu_model` (String)
- `power_policy` (String)

Optional:

- `compute_interface_name` (String)
- `compute_vlans` (String)
- `create_user` (Boolean) Whether to create a user on the cluster's workers. The default is 'false'.
- `dns1` (String) Primary DNS server for the HVM cluster. Requires a cluster layout with clusterVersion 2.0 or greater.
- `dns2` (String) Secondary DNS server for the HVM cluster. Requires a cluster layout with clusterVersion 2.0 or greater.
- `dns3` (String) Tertiary DNS server for the HVM cluster. Requires a cluster layout with clusterVersion 2.0 or greater.
- `dynamic_placement` (Boolean) When enabled, Dynamic Placement will automatically balance VMs across cluster hosts based on resource utilization. When disabled, VMs will only migrate to a new host if they are pinned to a specific host or failed over and not running on the preferred host.
- `no_proxy` (String) Comma-separated list of hosts that bypass the proxy. Requires a cluster layout with clusterVersion 2.0 or greater.
- `ntp1` (String) Primary NTP server for the HVM cluster. Requires a cluster layout with clusterVersion 2.0 or greater.
- `ntp2` (String) Secondary NTP server for the HVM cluster. Requires a cluster layout with clusterVersion 2.0 or greater.
- `overlay_interface_name` (String) Name of the host network interface used for the overlay (VXLAN) Open vSwitch bridge, for example `ens193`. Optional: Morpheus creates the overlay bridge only when it is set, and recommends setting it whenever overlay networks will be used. Applies to HVM 1.x cluster layouts; HVM 2.0 (virtual switch) layouts do not use it. Note that on Morpheus 9.0.x with an HVM 1.x layout, omitting it makes every host fail to build at the "HVM Host Build OVS Interface" step (`build-ovs.py` exits with `KeyError: None`), so set it until the appliance fix is available.
- `proxy` (String) Proxy server for the HVM cluster. Requires a cluster layout with clusterVersion 2.0 or greater.
- `search_domain` (String) DNS search domain for the HVM cluster. Requires a cluster layout with clusterVersion 2.0 or greater.
- `storage_interface_name` (String)
- `vcpu_placement_mode` (String)
- `virt_switch_name` (String) Name of the HVM virtual switch. Requires a cluster layout with clusterVersion 2.0 or greater.


<a id="nestedatt--timeouts"></a>
### Nested Schema for `timeouts`

Optional:

- `create` (String) A string that can be [parsed as a duration](https://pkg.go.dev/time#ParseDuration) consisting of numbers and unit suffixes, such as "30s" or "2h45m". Valid time units are "s" (seconds), "m" (minutes), "h" (hours).
- `delete` (String) A string that can be [parsed as a duration](https://pkg.go.dev/time#ParseDuration) consisting of numbers and unit suffixes, such as "30s" or "2h45m". Valid time units are "s" (seconds), "m" (minutes), "h" (hours). Setting a timeout for a Delete operation is only applicable if changes are saved into state before the destroy operation occurs.
- `read` (String) A string that can be [parsed as a duration](https://pkg.go.dev/time#ParseDuration) consisting of numbers and unit suffixes, such as "30s" or "2h45m". Valid time units are "s" (seconds), "m" (minutes), "h" (hours). Read operations occur during any refresh or planning operation when refresh is enabled.
- `update` (String) A string that can be [parsed as a duration](https://pkg.go.dev/time#ParseDuration) consisting of numbers and unit suffixes, such as "30s" or "2h45m". Valid time units are "s" (seconds), "m" (minutes), "h" (hours).

## Update limitations

~> Update support on `hpe_morpheus_cluster` is limited - only basic cluster information such as name, description, and labels can be updated. Additionally, certain `config` properties can be updated. Refer to the resource schema for full information.

~> The SSH password (`server.ssh_password_wo`) is set when the cluster is created and cannot be changed afterwards. A change to the configured value therefore plans a **replacement** of the cluster; the read-only `write_only_revision` records when it was last sent. The deprecated `server.ssh_password_wo_version` marker still works for the 2.2 release (changing it plans the same replacement; removing it does not) and will be removed in 2.6. A change to `server.ssh_password_wo` made outside Terraform (in the UI or by another tool) is reported as a warning on the next plan; because the attribute replaces the cluster, set it to the appliance's value or replace the cluster.

~> The HVM 2.0 network fields `dns1`, `dns2`, `dns3`, `search_domain`, `ntp1`, `ntp2`, `proxy`, and `no_proxy` can be changed on an existing cluster and are applied as an **in-place update** rather than a replacement. Morpheus reconciles the new values onto the cluster hosts through its daily node-settings drift-correction sync, so the hosts converge within a day. Two caveats follow: (1) convergence is **asynchronous** — `terraform apply` returns before the hosts are reconfigured; and (2) the reconciler only pushes non-empty values, so clearing a field (setting it back to empty) updates Terraform state but does not roll the hosts back on its own. By contrast, `virt_switch_name` has create/scale-out semantics (virtual switches are provisioned per host when a host is added), so a change to it still forces a **replacement**.

~> **Host profiles are attached and detached in place.** `host_profile_id` is applied through Morpheus's cluster host-profile attach and detach operations rather than the cluster request body, so changing it never replaces the cluster. Setting it attaches that profile (a different profile already attached is detached first). Removing it from the configuration, or setting it to `null`, **detaches** the profile on the next apply. The attached profile is read from the appliance on every refresh, so a profile attached outside Terraform (for example in the Morpheus UI) appears in the plan as a change to `null`, and applying detaches it; set `host_profile_id` to that profile's ID to keep it.

!> **Do not set NTP in two places.** `config_hvm.ntp1`/`ntp2` and an attached host profile's `system.ntp.servers` are reconciled onto the hosts by **two different mechanisms** — the daily node-settings sync and host-profile compliance remediation respectively — and both write the same `chrony.conf`. If `host_profile_id` is set alongside `config_hvm.ntp1`/`ntp2` and the attached profile also defines `system.ntp`, and the two disagree, the hosts flip between the values and the profile reports as drifted after every node-settings sync. Configure NTP in only one place: either the cluster's `config_hvm.ntp*` fields **or** the host profile's `system.ntp`, not both.

## Cluster layout upgrades

~> Changing `layout_id` forces the cluster to be **replaced** (destroyed and recreated). A layout reassignment in Morpheus only re-points the cluster's server group at the new layout; it does not reconfigure, re-provision, or roll the existing hosts, so it is not a safely idempotent in-place update that Terraform can converge to. The provider therefore treats a `layout_id` change as a replacement rather than an in-place update.

-> If a cluster's layout is changed out-of-band (for example, through the Morpheus UI), a subsequent `terraform plan` will detect the changed `layout_id` and propose a destructive replacement. Running `terraform apply -refresh-only` updates Terraform state to the observed `layout_id`, but it does **not** converge on its own: the configuration still specifies the old `layout_id`, so the next plan proposes the replacement again. To durably reconcile without recreating the cluster, either update `layout_id` in your configuration to match the reassigned layout, or add `lifecycle { ignore_changes = [layout_id, config_hvm] }` to the resource.

## Scaling HKS clusters

-> Workers of an HKS cluster can be added and removed **in place** by changing
`config_hks.manual.worker_hosts`. Workers are matched by IP address, so removing an address removes
exactly that node; Morpheus cordons and drains it first, and the machine itself is kept. New workers are
added before any is removed, using the cluster's SSH settings. A worker removed outside Terraform shows as
drift on the next plan and is added back. Adding a worker to a cluster that uses `server.ssh_password_wo`
needs the password to still be in the configuration. Any other change to `config_hks`, such as the
masters, CIDRs, or load balancer, **destroys and recreates the cluster**.

`worker_hosts` is the set of workers Terraform manages, not necessarily every worker in the cluster. A
worker added outside Terraform -- through the Morpheus UI, say -- is **left in place** by default: it is not
in `worker_hosts`, it appears in the computed `worker_hosts_all`, and every plan names it in a warning
while it is there. To manage it, add its address to `worker_hosts`. To have Terraform remove such workers
instead, set `remove_unmanaged_nodes = true`: the configured set is then the whole membership, a refresh
records the extra worker in `worker_hosts`, the plan shows its removal, and the next apply cordons, drains
and removes it. With that setting, an apply that would both add and remove workers is refused: a configured
host that Morpheus reports under a different address looks like one of each, and the wrong node could be
drained. Add first and remove in a later apply.

## Scaling HVM 2.0 clusters

~> The set of cluster hosts is fixed at create time by `server.ssh_hosts`. Changing `server.ssh_hosts` (for example, to add or remove a host) forces the cluster to be **replaced** rather than scaled in place; the provider does not support adding or removing hosts on an existing cluster. Plan host changes accordingly, since a replacement destroys and recreates the cluster.

## Import

External Kubernetes registrations can be imported by their numeric cluster ID. Other cluster types do not support import.

```shell
terraform import hpe_morpheus_cluster.external 5
```

Import reads the API URL and the external host's service plan, never the credentials into state. Configure `config_external_kubernetes` and a matching `server.service_plan_id` before planning. Import without credential digests assumes the configured write-only values are already applied until the next update records them. To detect credential changes immediately, append their SHA-256 digests to the import ID, for example `5#config_external_kubernetes.api_token_wo=<sha256>`. Include `config_external_kubernetes.service_access_wo=<sha256>` separated by `&` when both credentials are configured. These digests describe the credentials already registered, not replacement credentials.
