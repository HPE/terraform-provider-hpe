---
page_title: "HVM 2.0 Clusters: Create, Adopt and Manage Hosts"
subcategory: "Guides"
---

Use `hpe_morpheus_cluster` to create or adopt an HVM cluster, then manage its hosts through
`server.ssh_hosts`. Add an entry to join a prepared machine; remove an entry to remove a host.
On an **HVM 2.0 Manual-layout cluster with `config_hvm` configured**, these changes update the
cluster in place.

For all available settings, see the [cluster resource reference](../resources/morpheus_cluster.md).

## Prerequisites and Safety

- Prepare each machine with the supported HVM host OS, networking, storage and working SSH
  access. The cluster resource joins prepared machines; it does not install their base OS.
- Set `server.ssh_username` and either `server.ssh_key_pair_id` or `server.ssh_password_wo`.
  The account needs permission to configure HVM. Never commit passwords to HCL.
- For removal, use a **master-tenant user assigned only the built-in System Admin role**, with
  full inventory permissions. Terraform must be able to check every guest on the host.
- For an SDN-enabled cluster, complete the plugin/controller setup and prepare new hosts for
  SDN **before joining them**.

Keep the layout, `config_hvm` and shared `server` settings unchanged when scaling. Older HVM
layouts do not support in-place host changes. Switching from `config_hvm` to generic `config`
leaves the hosts in place but ends in-place host management: a later host-list change requires
cluster replacement.

### Protect the cluster with `lifecycle`

Add this block inside the cluster resource:

```hcl
lifecycle {
  prevent_destroy = true
}
```

It blocks accidental cluster destruction or replacement, including replacement caused by a
change to a creation-only setting. **It does not protect individual hosts or their guests:**
host removal is an in-place update and can still proceed.

If this guard blocks a plan, inspect the replacement-causing changes rather than removing the
guard. It cannot prevent deletion through Morpheus, and removing the resource block from HCL
also removes the protection.

## Create or Adopt a Cluster

Choose one path. **Import an existing cluster**; declaring a new resource without importing it
asks Morpheus to create another cluster.

### Create a new cluster

Configure the HPE provider for your appliance. This example looks up the cloud, group, layout,
service plan and SSH key pair by name. Replace the names, addresses and interface with your
environment's values.

The layout must be **HVM 2.0 Manual** and the service plan must suit it. The SSH key pair must
already exist in Morpheus, with its public key authorised on every host for `ssh_username`.
Data-source lookups do not create these objects or prepare the machines.

```hcl
data "hpe_morpheus_cloud" "hvm" {
  name = "HVM"
}

data "hpe_morpheus_group" "hvm" {
  name = "HVM"
}

data "hpe_morpheus_cluster_layout" "hvm" {
  name = "HVM 2.0 Cluster on HVM/Ubuntu 26.04"
}

data "hpe_morpheus_service_plan" "manual" {
  name                = "Default Manual"
  provision_type_code = "manual"
}

data "hpe_morpheus_key_pair" "hvm" {
  name = "hvm-host-key"
}

resource "hpe_morpheus_cluster" "hvm" {
  name      = "hvm-cluster"
  cloud_id  = data.hpe_morpheus_cloud.hvm.id
  group_id  = data.hpe_morpheus_group.hvm.id
  layout_id = data.hpe_morpheus_cluster_layout.hvm.id

  config_hvm = {
    cpu_arch         = "x86_64"
    cpu_model        = "host-model"
    power_policy     = "balanced"
    virt_switch_name = "vSwitch0"
  }

  server = {
    service_plan_id          = data.hpe_morpheus_service_plan.manual.id
    ssh_username             = "hvadmin"
    ssh_port                 = 22
    ssh_key_pair_id          = data.hpe_morpheus_key_pair.hvm.id
    management_net_interface = "eth0"

    ssh_hosts = [
      { name = "hvm-1", ip = "10.0.0.11" },
      { name = "hvm-2", ip = "10.0.0.12" },
      { name = "hvm-3", ip = "10.0.0.13" },
    ]
  }

  lifecycle {
    prevent_destroy = true
  }
}
```

Use your appliance's exact layout name; its data source exposes `cluster_version` for checking
the version. Supply enough prepared hosts for your deployment and any additional storage,
networking, DNS or time-service settings it requires.

```shell
terraform init
terraform plan -out=create-cluster.tfplan
# Review the plan before applying it.
terraform apply create-cluster.tfplan
terraform plan
```

The creation plan should create only the intended resources. Afterwards, check host health and
provisioning history in Morpheus and reach a no-change plan before adding workloads or scaling.

This creates the HVM cluster, **not its SDN infrastructure**. Install and configure the SDN
plugin/controller and onboard the cluster separately if needed.

### Adopt an existing cluster

With Terraform 1.5 or later, configure the provider and add this import block. Replace `4` with
your cluster ID; do not declare the target resource yet.

```hcl
import {
  to = hpe_morpheus_cluster.hvm
  id = "4"
}
```

Generate a starting configuration:

```shell
terraform init
terraform plan -generate-config-out=generated-cluster.tf
```

Before applying it:

- Add `lifecycle { prevent_destroy = true }`.
- **Keep every existing host in `server.ssh_hosts`.** Import adopts the whole membership.
  A shorter list plans removals, not partial adoption.
- Check the recovered settings and resolve validation errors. Import rejects conflicting
  settings across hosts. Do not guess missing creation settings, such as the original volume
  request: adding them can force replacement.
- Supply SSH credentials for future additions. Passwords are not imported; treat generated
  HCL and saved plans as potentially sensitive.

`server.lvm_enabled = false` can be kept or omitted; unset and off are equivalent.

```shell
terraform plan -out=adopt.tfplan
# Proceed only if the plan imports without updating, replacing or destroying the cluster.
terraform apply adopt.tfplan
terraform plan
```

If you already have matching HCL, use the import block without generating configuration, or
run `terraform import hpe_morpheus_cluster.hvm 4`. Reach a no-change plan before scaling.

### Hosts changed outside Terraform

Hosts that join after creation or import are left alone by default. They appear in
`server.ssh_hosts_all` and a warning. Add their IP and name to `server.ssh_hosts` to manage them.

Set `remove_unmanaged_nodes = true` only if **every host missing from your list should be
removed**. First apply that setting, then review the removal plan produced by the next refresh.
With this option enabled, make additions and removals in separate applies.

If a managed host is removed outside Terraform but remains in your configuration, the next
apply adds it back. SDN-enabled clusters first allow time for its teardown, as described below.

## Add a Host

### Prepare the machine

Preparation can be automated. For example, Terraform can provision a nested host VM with
`hpe_morpheus_instance` and `hpe_morpheus_image`, then invoke an installer or configuration
workflow. A `terraform_data` resource with `local-exec` can call your preparation script.
Those scripts and readiness checks are your automation, not part of the cluster resource;
a nested-VM example is not a bare-metal installation workflow.

Use dependencies or separate applies to finish preparation before joining the host. Creating a
VM does not mean its OS installation and services are ready.

**SDN ordering matters:** for an already SDN-enabled cluster, finish dataplane preparation and
any required reboot before joining the new host. Joining can trigger SDN onboarding immediately.
For a new deployment, you can instead create the cluster, prepare its hosts for SDN, then
onboard the cluster.

### Update the host list

Add the new entry without changing other settings. For example, add `hvm-3` to an existing
two-host list:

```hcl
# Inside the existing server block:
ssh_hosts = [
  { name = "hvm-1", ip = "10.0.0.11" },
  { name = "hvm-2", ip = "10.0.0.12" },
  { name = "hvm-3", ip = "10.0.0.13" },
]
```

```shell
terraform plan -out=add-host.tfplan
# Check: in-place cluster update, with only the intended host added.
terraform apply add-host.tfplan
terraform plan
```

Terraform waits for provisioning, post-provision configuration and, if enabled, SDN
registration. Check the host's health before placing workloads on it.

Hosts are matched by IP. Changing only `name` renames the host record; changing its IP is
not a rename.

### Allow enough time

Hosts are handled one at a time. The default update timeout is **90 minutes** for managed HVM
membership. One SDN-enabled addition can use up to 45 minutes for provisioning, 15 minutes for
post-provision work and 20 minutes for SDN registration. Evacuation can take another 30 minutes
before removal begins.

For several host changes, increase the resource's timeout to cover the combined work:

```hcl
timeouts = {
  update = "4h"
}
```

## Remove a Host

**Every guest must leave, including powered-off VMs.** Terraform refuses to remove the last
host or one whose guest inventory it cannot verify.

Choose how to empty the host:

- **Move guests yourself:** migrate them through Morpheus, then remove the host's entry from
  `server.ssh_hosts`.
- **Request evacuation:** remove the entry and set the following at the resource's top level:

  ```hcl
  evacuate_hosts_on_removal = true
  ```

Evacuation is off by default. When enabled, Terraform asks Morpheus to enter maintenance mode
and migrate the guests, including stopped VMs. Morpheus queues the work and chooses the
destinations. Ensure the other hosts have enough capacity and meet the guests' storage and
placement requirements.

Terraform waits up to 30 minutes for the host to be empty **and** recorded in maintenance
before removing it. It follows an already-running maintenance job rather than starting another.
If evacuation is refused, fails or times out, the host is not removed. **Completed migrations
are not rolled back.** Check the host and the error message before retrying.

```shell
terraform plan -out=remove-host.tfplan
# Check: in-place cluster update, with only the intended host removed.
terraform apply remove-host.tfplan
terraform plan
```

Check the guests on their destination hosts afterwards. If a delete-approval policy holds the
removal, approve it in Morpheus and apply again; Terraform reports the hold rather than bypassing it.

Removal keeps the machine but deletes its Morpheus host record. Cluster teardown can change
the installed configuration, including uninstalling the SDN dataplane and reverting boot settings.
Recheck preparation before reusing the machine.

## SDN Considerations and Troubleshooting

### What the SDN checks mean

Terraform detects SDN automatically on a cluster already onboarded through the HPE Morpheus
SDN plugin. It normally refuses membership changes while a plugin operation or host onboarding
is unfinished. A host whose post-provision work failed before SDN started can be handled separately.

After a removal, Terraform waits **two minutes** to allow background SDN teardown. If refresh
discovers a managed host removed by hand or through a delete approval, the next membership
change waits out the same period, counted from when the departure was noticed.

**This delay is a precaution, not proof that teardown succeeded.** The API does not expose a
reliable per-host completion result. Likewise, registration metadata does not prove network
connectivity. Check the plugin's logs and test networking. Read access to **Operations: Alarms**
helps Terraform report SDN pre-flight failures sooner.

### Recover from a failed apply

Check Morpheus before retrying: a host may already have joined, or some guests may have moved.

| Problem | What to check |
|---|---|
| Evacuation refused or failed | Resolve the reported storage, placement or capacity restriction. Include stopped VMs. |
| Maintenance job never started | Check the appliance job queue and the host's current status before retrying. |
| Provisioning or post-provision work failed | Inspect the named cluster history entry. Fix the underlying problem; a failed add may leave a host record behind. |
| SDN unsettled or onboarding timed out | Check plugin operations, alarms and logs. Recover through the supported plugin workflow before changing membership again. |
| Inventory or permission check failed | Check the API user's permissions and appliance health. An unreadable host is not assumed empty. |
| Ambiguous membership | Check for IP aliases. With `remove_unmanaged_nodes`, apply additions separately from removals. |
| Plan would replace the cluster | Check the layout, `config_hvm` and changes to creation-only settings. Keep `prevent_destroy` in place. |
| Cannot discard managed membership | Keep `server.ssh_hosts` configured and list the hosts to retain. To stop managing the whole cluster without deleting it, remove it from Terraform state. |

Do not repeatedly delete and re-add a host or clear SDN metadata to bypass a refusal: background
work may still be running. Collect the host's provisioning history, SDN alarms and appliance
logs before attempting recovery.

### Before reusing a removed machine

- Recheck networking, storage and SDN preparation. With SDN plugin 1.1.0, repeated onboarding
  has been observed to increase the configured hugepage reservation. Check next-boot settings
  before rebooting.
- A host removed in maintenance mode can retain `/opt/morpheus-node/.maintenance` after rejoining.
  This marker suppresses an agent self-recovery reboot. Have an administrator clear stale
  maintenance state only after the host is healthy—not while it is still being evacuated or repaired.
