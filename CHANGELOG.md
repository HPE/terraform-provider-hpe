# v2.4.0 Release Notes

## Breaking changes

### `hpe_morpheus_budget`: `year` can no longer be combined with `start_date` and `end_date`

A budget follows either a calendar year (`year`) or a custom period (`start_date` and `end_date`),
not both. Earlier releases accepted all three together and silently ignored the dates, so the budget
followed `year`. A configuration that sets all three now fails to plan with *Invalid Attribute
Combination*. To keep the budget as it is, remove `start_date` and `end_date`; that plans no change.
To move the budget to the dates instead, remove `year`: the dates must then be a custom period
(exactly 1, 2 or 3 whole years, from the first day of a month to the last day of one), and the next
apply changes the budget's period on the appliance.

## Deprecations

- `hpe_morpheus_images` data source: `labels` and `all_labels` are deprecated in favour of
  `labels_set` and `all_labels_set`, and will be removed in a future release. The API takes
  several labels on both filters — any of them for `labels`, every one for `allLabels` — but the
  data source declared each as a single string, so it could only ever send one, and `all_labels`
  could not mean anything `labels` did not. The new arguments are sets of strings: `labels_set`
  matches an image carrying any of the labels given, `all_labels_set` one carrying every one. The
  strings keep working as a list of one label, a configuration that sets either now gets a
  deprecation warning, and each conflicts with its set. Changing `labels = "gold"` to
  `labels_set = ["gold"]` plans no change.

## New resources

### Actions: `hpe_morpheus_cloud_refresh` and `hpe_morpheus_integration_refresh` (MORPH-21069)

The provider's first Terraform **actions** (Terraform 1.14 or later). Both refresh something Morpheus
otherwise syncs on its own schedule, and by default wait for the sync to finish, reporting progress and
failing if the sync does:

- **`hpe_morpheus_cloud_refresh`** — sync a cloud now (`cloud_id`); or queue its `daily` inventory or
  `costing` invoice job (`mode`, with `period` and `rebuild` for costing).
- **`hpe_morpheus_integration_refresh`** — sync an integration now (`integration_id`): a Git repository's
  new commits, an automation server's inventory.

Invoke them on demand with `terraform apply -invoke=action.<type>.<name>`, or trigger them from any
resource's `lifecycle.action_trigger` — including the provider's older resources, since Terraform
evaluates the trigger. The *Actions* guide covers both, and the caveat that a trigger fires on the
resource's own changes, not on what it points at.

### `hpe_morpheus_guidance_recommendations` data source (MORPH-21064)

Lists the appliance's guidance recommendations — the savings and utilisation findings (shutdown,
resize, host and datastore capacity, host balancing, reservations, orphaned resources) produced under
the thresholds `hpe_morpheus_setting_guidance` sets. Every page is read, however many the appliance
serves per request, and a listing that cannot be
read to its end is an error rather than a partial result — which includes an appliance on a
community licence, where only the first page of recommendations is served; `type`, `severity` and
`state` filter on the appliance, `cloud_id` after reading. Without `state` the open recommendations
are listed, as the appliance's own listing does; `processed`, `ignored` and `any` select the others.
The list is ordered by id, so it does not reorder between reads. Each recommendation carries its type,
severity, state, the proposed action, the estimated saving and currency, and the resource and cloud it
is about. The `hpe_morpheus_setting_guidance` docs now say what destroy does: it forgets the resource
and leaves the appliance's thresholds as they are, since the API has no operation to reset them.

### `hpe_morpheus_instances` data source

Instances can now be discovered by criteria rather than one at a time by `id` or exact `name`. The
data source returns a summary record for every matching instance — identity, status, placement
(cloud, group, cluster), type, layout, plan, owner, labels, tags and the ids of its servers and
containers — under the same names and nesting as `hpe_morpheus_instance`, less the per-container
detail, interfaces, volumes, controllers, environment variables and configuration. Its usual purpose
is to resolve the set of instances another resource or a `for_each` acts on.

- Every filter the API offers is a server-side argument, so it narrows what is downloaded:
  `instance_id` and `uuid`; placement (`cloud_id`, `group_id`, `plan_id`, `server_id`,
  `parent_server_id`, `container_id`); what the instance is (`instance_type`, `instance_category`,
  `plan_code`, `plan_name`); `status`, `environment`, `agent_installed`, `created_by_id`, `phrase`,
  `description`, `last_updated` and the `expire_*` and `shutdown_*` ranges. `labels` matches an
  instance carrying any of the labels given; `all_labels` requires every one. `show_deleted`,
  `deleted`, `instance_level`, `include_system`, `include_tenants` and `tenant_id` widen or scope
  the read rather than narrow it.
- `filter` blocks match a field — `name`, `display_name`, `description`, `status`, `environment`,
  `host_name`, `uuid`, the instance type, layout, plan, cloud, group, cluster, tenant and creator
  — against regular expressions, client-side, on what the server returned. A single `name` filter
  whose expression starts with a literal also narrows the server-side read.
- `instances` is a set: the server pages by a non-unique key, so no order is promised. Use `one()`
  when exactly one match is expected.

This also answers a limit of the singular data source: the API's name filter matches an instance's
display name where it has one, so `hpe_morpheus_instance` cannot find by `name` an instance whose
display name differs from its name. `hpe_morpheus_instances` with a `filter` on `display_name` or
`name` can.

## Improvements

### `hpe_morpheus_setting_guidance` data source

New: reads the appliance's guidance settings — the thresholds the guidance discovery uses for its
power (shutdown) and right-size (CPU and memory) recommendations — as a singleton with no arguments.
The attributes are those of the `hpe_morpheus_setting_guidance` resource, read-only, so a
configuration that does not manage the thresholds can still act on them. Reading them needs the
same *Guidance Settings* role permission as writing them.

### `hpe_morpheus_cluster`: register an existing Kubernetes cluster (MORPH-20060)

The new `config_external_kubernetes` block registers an already-running Kubernetes cluster with the
appliance (cluster type `external-kubernetes-cluster`, a layout of provision type `external`). It takes
the API endpoint (`api_url`) and the credentials Morpheus uses to reach it — a bearer token
(`api_token_wo`) and/or a kubeconfig (`service_access_wo`) — as **write-only** attributes, so they
need Terraform 1.11 / OpenTofu 1.11 or later and never enter state or plan output when using this
block. External registrations can also be imported by numeric cluster ID, restoring the API URL and
service plan without copying credentials into state. Credentials explicitly supplied through generic
resource `config` still enter state as configured; use the typed write-only block instead. The
separate MORPH-19991 fix in v2.3.0 withholds API credential keys in the data source and warns about
credentials retained in previously imported state. Historical state versions are not sanitized.

Because Morpheus cannot change a registered cluster's endpoint or credentials, a change to the block
plans a **replacement** of the registration; a credential changed on the appliance outside Terraform
is reported as a warning on the next plan (the provider compares a digest, never the value).
Destroying the resource only **unregisters** the cluster from the appliance: the Kubernetes cluster
itself, and the workloads on it, are left running.
### `hpe_morpheus_cluster`: the hosts of an HVM 2.0 cluster are added and removed in place (MORPH-20612)

Existing HVM 2.0 Manual clusters can also be imported by ID. Import reconstructs the host set and
recoverable shared bootstrap settings, refusing inconsistent per-host values rather than guessing.
Passwords are withheld. An unchanged imported configuration can be planned without replacing the cluster.
Host removal requires unscoped master-tenant System Admin inventory access, complete host and child-VM
listings, and an unambiguous server identity. It preserves underlying resources explicitly and waits for
the specific server record to disappear. Removing the entire managed host configuration is rejected.
`evacuate_hosts_on_removal` (off by default) has a host that still runs virtual machines put into
maintenance mode, which migrates them, and removed once it is empty.
On a cluster with SDN enabled, where Morpheus hands each joining and leaving host to the SDN plugin in
the background, each change is followed through: an added host is waited for until the plugin has
registered it with the controller (a pre-flight alarm or the timeout fails the apply, the host staying in
the cluster for recovery with the plugin), a removed host is followed by a quiet period for the plugin's
offboarding, and membership does not change while a plugin operation is in progress or a member is not
registered.
Failed provisioning diagnostics point to authenticated appliance history rather than exposing script
output that could contain credentials. A new guide, *HVM 2.0 Clusters: Create, Adopt and Manage Hosts*, covers
host preparation, the add/remove sequence, adoption, clusters with SDN and the refusal messages.

`server.ssh_hosts`, which used to be fixed when the cluster was created — any change replaced the
cluster — is now the set of hypervisors Terraform manages, changed **in place**: a new entry converts
that existing machine into a hypervisor of the cluster through the cluster's Add Worker API, with the
cluster's SSH settings, service plan and `config_hvm`; a removed entry removes the host from the cluster
and from Morpheus, keeping the machine; a changed `name` renames the host; a host removed outside
Terraform is added back. A host that still runs virtual machines is not removed. `ssh_hosts` is the set
Terraform manages: a host added outside Terraform is left in place, listed in the new computed
`server.ssh_hosts_all` and named by a warning on every plan; `remove_unmanaged_nodes` makes the
configured set the whole membership, as it does for HKS workers, with the same refusal of an apply that
would both add and remove hosts. `hpe_morpheus_host`'s hint for the `mvm` type points here. Other
cluster types keep the previous behaviour: a change to `ssh_hosts` replaces the cluster.

### `hpe_morpheus_cluster`: HPE Kubernetes Service clusters on existing machines (MORPH-21288)

The new `config_hks` block creates an HPE Kubernetes Service (HKS) cluster on machines that already
exist, over SSH, using an HKS layout of the **Manual** provision type (standard, HA, Hybrid and Hybrid
HA). It takes the Kubernetes settings (the pod and service CIDRs, the registry integration, the image
server for an air-gapped bootstrap), the API load balancer the Hybrid HA layouts need, and the
existing masters and workers by IP address; the layout decides how many masters are required, the
worker count the cluster is held to and which options apply, and the provider checks the
configuration against it at plan time. SSH access,
LVM, the data device and the new `server.software_raid_enabled` are set on `server`. Deleting the
cluster keeps the machines.

Changing `config_hks.manual.worker_hosts` adds or removes workers **in place**: a new address is
joined to the cluster before any is removed, and a removed address is cordoned and drained first; any
other change to the block replaces the cluster. `worker_hosts` is the set of workers Terraform
manages: a worker added outside Terraform is left in place, listed in the computed
`worker_hosts_all` and named by a warning on every plan. Setting the new `remove_unmanaged_nodes`
(default `false`) makes the configured set the whole membership instead — the plan shows the extra
worker's removal and the next apply drains and removes it — and refuses an apply that would both add
and remove workers, since a configured host reporting a different address would look like one of
each.

### `hpe_morpheus_cypher_secret` rebuilt on the plugin framework; object mode; a secret can stay out of state (MORPH-21043, MORPH-21127)

The resource and its data source move from the legacy SDK to the plugin framework. The schema is
unchanged (`key`, `value`, `ttl`, `id`) and existing state loads as is — no state surgery and no
replacement on the first plan — with these additions:

- **`value_json`**: a secret stored in the cypher's **object mode**, each field of the JSON object a
  separate entry in the secret (for example `jsonencode({ username = "svc", password = "..." })`).
  Read back as the stored object; a re-encoding of the same object (key order, whitespace) is not a
  change. The data source reads an object-mode secret as `value_json` too.
- **`value_wo`** and **`value_json_wo`**, write-only forms of the two: sent to Morpheus and never
  stored in the state file. Exactly one of the four value attributes is set. A change is detected
  through a sha256 digest kept in the resource's private state, and a change made in Morpheus itself
  (the Cypher UI, another client) is detected on refresh by comparing what Morpheus holds with what
  was last written; either plans an in-place update that writes the configured value back.
  `write_only_revision` records when it was last written.
- Import takes the secret's **key** and reads the secret into state (`value` or `value_json`), so a
  configuration that keeps it in state plans no change; the legacy resource could not import a
  secret it could then read. A write-only configuration takes the secret over with one write, or is
  imported with the digest of its configured value (`<key>#value_wo=<sha256 hex>`) to keep it out of
  the state file from the start.

Two behaviour changes fix a defect reported from a customer POC. A changed value or `ttl` is now
written **in place** — Cypher's write is a create-or-update — where the legacy resource destroyed
and recreated the secret; and a write whose read-back Morpheus answers with 404 is an error that
names the path, where the legacy resource emptied its state and Terraform failed with *Provider
produced inconsistent result after apply … Root object was present, but now absent*, leaving the
secret to be destroyed by hand. A secret deleted in Morpheus, or whose lease has expired, is still
recreated on the next apply. `hpe_morpheus_cypher_tfvars` is unchanged.

### Budgets: the amount, the forecast model and a custom period (MORPH-21061, MORPH-21060, MORPH-21062)

`hpe_morpheus_budget` can now say how much the budget is. `costs` is the list of amounts, one per
interval of the period in interval order — one for `interval = "year"`, four per year for `quarter`,
twelve per year for `month` — as decimals in the account's currency (a budget has no currency of its
own; `currency` is read back with `total_cost` and `average_cost`). The number of amounts is checked
against the period at plan time, and every interval needs its amount: a single amount is accepted
only for a period with one interval, since Morpheus would apply it to the first interval alone and
not spread it over the rest. A budget created without `costs` has no amounts; removing `costs` later
keeps the current amounts, so set explicit zeros to clear them. A budget must also say which period
it covers, `year` or `start_date` and `end_date`: a configuration with neither is now refused at plan
time with *Missing budget period*, where it used to be planned and then fail during the apply with
*Provider produced inconsistent result*, because Morpheus gives such a budget the current year.
`forecast_type_id` selects the forecast model and can be removed to
clear it. A budget that already has a forecast model, imported or managed from before the attribute
existed, keeps it when the configuration does not set one; a budget imported with a configuration
that does set it shows one in-place update on the first plan afterwards. When the configuration
matches the budget as imported that update changes none of its settings; when it differs, for
example a different forecast model, the update applies the difference. Either way it lets a later
removal be applied. A budget that does not follow a calendar year gives `start_date` and `end_date`
(`YYYY-MM-DD`, exactly 1, 2 or 3 whole years) instead of `year`; the two attributes existed before
but were never sent or read, so a configured period was silently ignored. The period is checked at
plan time whether or not `costs` is set: `start_date` must be the first day of a month and `end_date`
the last day of one, because the appliance lays the period out in whole months, and a date that is
not on the calendar (`2027-02-30`) is refused there too rather than during apply.

The `hpe_morpheus_budget` data source, moved to the plugin framework, returns the same — scope,
period, interval, amounts, forecast model, currency and totals — plus `intervals`, the appliance's
budgeted-versus-spent figures for each interval, so a budget's status can be read from Terraform.
The spent figures keep the decimals the appliance returns (`0.12` is `0.12`).

### Prices: the price details are readable (MORPH-21063)

The `hpe_morpheus_price` and `hpe_morpheus_price_set` data sources, moved to the plugin framework
and looked up by `id`, `name` or `code`, return the price's type, unit, amount, custom amount, markup,
cost, currency, charging rule and what it applies to (volume type, datastore, platform, software), and
a price set's type, unit, scope (cloud, resource pool, tenant) and the prices it contains, each with
the tenant that owns it (`tenant_id`). They returned only `id`, `name` and `code` before.

A lookup by `name` or `code` on the budget, price and price set data sources reads every page of the
listing, so a match beyond the first page is found and a duplicate there is reported as ambiguous,
with the ids that matched. Price and price set lookups resolve to the active record, as before:
deleting a price or price set only deactivates it, so a name is often shared with deactivated
records, and those no longer make the lookup ambiguous. A record that exists only deactivated is now
found too, where the lookup used to report nothing. A lookup by `id` of a budget, price or price set
that does not exist is an error, as a lookup by name always was; the legacy data sources returned
empty attributes instead, which usually surfaced later as an obscure error elsewhere in the plan.

### Users and groups: the settings the API has that the resources lacked (MORPH-21066, MORPH-21067)

- **`hpe_morpheus_user`** gains `enabled`: a user account can be disabled and re-enabled in place.
  It has no default: a new user is enabled, and a user that is already disabled on the appliance
  (disabled in the UI, or imported that way) stays disabled until the configuration sets
  `enabled = true`. The provider refuses to disable the user it is itself signed in as, since
  Morpheus deletes a disabled user's access tokens.
- **`hpe_morpheus_group`** gains its integration settings — `dns_integration_id`,
  `cmdb_integration_id`, `change_management_integration_id`, `service_registry_integration_id`,
  `config_management_integration_id` (each cleared when removed) and `cmdb_discovery` — so a group's
  integration behaviour is managed declaratively rather than in the UI after the fact.
  `cmdb_discovery` has no default either: a group keeps its current setting until the configuration
  sets one. The settings are sent only when one of them changes, so an update of anything else
  leaves the group's configuration on the appliance untouched.

  **Upgrade note.** The five integration ids are read from the appliance, so a group that already
  has an integration set in the Morpheus UI shows it in state after the first refresh, and a
  configuration that does not mention it plans to **remove** it (for example
  `config_management_integration_id: 7 -> null`). Add the ids to the configuration before the first
  apply to keep them. Clearing or changing `dns_integration_id` detaches the previous integration
  only when it is a Microsoft DNS or Consul integration; any other DNS integration type stays
  attached and has to be removed in Morpheus.

### Guide: scheduled reports by email

A new guide shows how to produce a report (a tenant's users and instances, say) and email it on a
schedule from Terraform: an operational workflow of a script task and an email task, run by a job on
an execute schedule, with the script's output reaching the email through the workflow's task
results.

### `hpe_morpheus_service_plan`: visibility, permissions and the remaining plan settings (MORPH-21065)

A plan can now be made private and scoped from Terraform:

- **`visibility`** (`public`, the default, or `private`) and **`tenant_ids`**, the tenants that can see a
  private plan (the tenant the provider is signed in as always can and is not listed; removing the
  attribute clears them). `tenant_ids` is for the master tenant: Morpheus does not report a plan's
  tenants to any other tenant, so the provider refuses it there at plan time.
- **`resource_permissions`** — the groups the plan is offered in for provisioning and reconfiguring:
  `all = true` (the default when not set) or `group_ids`.
- **`region_code`** (cleared when removed), **`max_gpus`** and **`custom_max_data_storage`**. A plan
  that already has a region or customizable data volumes, imported or managed from before these
  attributes existed, keeps them when the configuration does not set them.
- **Removal after import or upgrade.** A plan imported, or last applied by an earlier release, with a
  configuration that sets `region_code`, `tenant_ids`, `max_disks` or `price_set_ids` shows one
  in-place update on the first plan afterwards.
  When the configuration matches the plan as imported, the update re-sends the values the plan already
  has and none of the settings this resource manages change; when it differs, the update applies the
  differences. Either
  way it records what the configuration sets, so that removing one of them later clears it. Before,
  such a removal was planned as no change and the value stayed on the appliance (a removed tenant kept
  its access to the plan).
- **`last_updated`** — read-only: when the plan was last updated on the appliance. It shows as known
  after apply in any plan that updates the service plan.
- **`editable`** — set on create only (changing it replaces the plan). A plan created with
  `editable = false` is locked on the appliance; the provider refuses to plan a change Morpheus would
  ignore and says which attributes are locked.

### `hpe_morpheus_image`: synced and system images are found by name

A lookup by `name` sent no image filter, so the API applied its own default and considered only
user-uploaded images: a synced or system image — the cloud-provided images most instances are
provisioned from — could not be found by name, only by `id`. The lookup now considers all images.
A new `filter_type` argument narrows it: `User` restores the previous behaviour, `Synced` considers
only images synced from a cloud and `System` only system images; it is ignored with `id`. Where
several images share a name and type, the "multiple images were returned" error now lists their
ids, so the lookup can be narrowed with `filter_type` or made by `id`.

## Bug fixes

### `hpe_morpheus_cluster`: `server.lvm_enabled` was not applied

The API reads the setting as the string `on`, and a boolean is not read, so `lvm_enabled = true` had
no effect unless the server had more than one volume. It is now sent in the form the API reads, for
every cluster type; the attribute stays a boolean.

### `hpe_morpheus_service_plan`: memory ranges on Morpheus 9.1 (MORPH-21130)

Morpheus 9.1 stores a plan's memory ranges (`config_ranges.min_memory`, `max_memory`) in bytes but reads a
request's values in the unit of `memory_size_type`, so the byte values the resource sent were multiplied
by 1 MiB and every apply failed with "Provider produced inconsistent result after apply". The resource
now sends the ranges as the appliance expects for its version and reads bytes back everywhere; a value
that is not a whole number of the unit is reported, since 9.1 cannot store it. The attributes stay in
bytes.

### `hpe_morpheus_cloud`: an attribute set to `""` no longer fails the apply (MORPH-21042)

A configuration-map attribute configured as an empty string — `appliance_url = ""`,
`data_center_name`, `external_id` or `keyboard_layout` — failed every apply,
create included, with *Provider produced inconsistent result after apply … was cty.StringVal(""),
but now null*: Morpheus stores an empty value as unset and the read mapped that to null while the
plan carried `""`. A configured `""` is now read back as `""`; an omitted attribute still reads as
null.

### `hpe_morpheus_service_plan`: `config_ranges` stays null after a Morpheus UI edit (MORPH-21044)

Saving a plan in the Morpheus UI leaves `config.ranges` behind as an object of empty members. A
resource that configured no `config_ranges` then read it back as a block of nulls, so the next apply
failed with *.config_ranges: was null, but now cty.ObjectVal(…)* and the next plan showed a change
the resource could not apply. An all-empty `ranges` is now read as null; a block with a value is
read as before. A `config_ranges` block the configuration does set is read back as a block even when
every member is null.

### `hpe_morpheus_task_shell_script` / `hpe_morpheus_task_powershell_script`: a clear error for an unknown Git repository (MORPH-21045)

A `source_type = "repository"` task whose `repository_id` Morpheus did not know — the Git
integration not added yet, or the wrong id — failed with a bare *500 Looks like the server threw a
gasket* (Morpheus saves the task without a repository and fails later). The provider now requires
`repository_id` for a repository source at plan time, and checks before the create or update that
Morpheus knows the repository, listing the ones it does, or saying to add the Git integration first.
If the list of repositories cannot be read (a role without access to it), the check is skipped with a
warning rather than failing the apply. A `repository_id` on another source type has no effect —
Morpheus ignores it — and is now reported as a warning; such configurations keep applying. The
attribute's description now says which id it takes: a repository of a Git integration, not the
integration.

# v2.3.0 Release Notes

## Support

Bug fixes and features ship in the next release; upgrade to the latest version before reporting
issues. Security fixes may be backported to the final release of the previous major version at the
maintainers' discretion. This policy also applies to tfmigrator.

HPE Morpheus functionality is supported by HPE; HPE OpsRamp support is best-effort.
Earlier releases are documented in [HISTORY.md](./HISTORY.md).

## Breaking changes and upgrade notes

Write-only attributes require **Terraform 1.11 or later, or OpenTofu 1.11 or later**.

- **OpsRamp alert correlation:** `algorithm_correlation.alerts_time_window` is now a number.
  Change `alerts_time_window = "30"` to `alerts_time_window = 30`. Existing state upgrades
  automatically.
- **OpsRamp policy targeting:** `organization_matching_type` accepts only `ALL` and `INCLUDE`
  on alert correlation, escalation, prediction and first-response policies. Replace `EXCLUDE`
  with `ALL`, or `INCLUDE` with an explicit `included_clients` list.
- **Appliance settings:** `smtp_password`, `proxy_password` and `currency_provider_api_key`
  keep their names but become write-only. Existing state upgrades automatically; the first plan
  shows one `write_only_revision` update to re-send configured credentials.
  `stats_retainment_period` now takes effect and accepts only 30, 60 or 90.
- **Backup settings:** `default_backup_storage_bucket_id` and `default_backup_schedule_id`
  now take effect instead of being silently ignored (MORPH-20485). Retention must be at least 1;
  previously accepted zero and negative values are rejected.
- **Integration secrets:** the first apply after upgrading or importing re-sends configured
  secrets once to establish change tracking. Subsequent plans are clean (MORPH-20064).

## Deprecations

Scheduled for removal in **2.6**:

- `hpe_morpheus_setting_backup.retention_days`: use `retention_count`. The value counts successful
  backups, not days. Renaming the argument with the same value plans no change; do not set both.
- `hpe_morpheus_network_pool.ip_ranges`: use `ip_address_ranges` to manage every range in a pool.
  Migrating the same values plans no change (MORPH-15713).
- `hpe_morpheus_network_router_nat` data source: `action` and `firewall` are always null because
  the API does not return them. The resource is unaffected (MORPH-14596).

Also deprecated:

- `hpe_morpheus_network`: replace `subnet_ip_server_id` in `config_nsxt` and `config_nsx_cloud`
  with `subnet_ip_server_path`. NSX-T DHCP profiles require a policy path, not a numeric ID.
  The arguments conflict and are both write-only; no state migration is required.

## New resources and data sources

### Appliance setup (MORPH-20057)

`hpe_morpheus_appliance_setup` initialises a new appliance, creating its master tenant and first
administrator, with an optional licence. Credentials are write-only. It waits for the API to start
(default create timeout: 40 minutes), adopts an already initialised appliance and supports import
by appliance URL. Destroy leaves the appliance unchanged.

### Hosts (MORPH-13976)

- `hpe_morpheus_host`: manage virtual and physical hosts, including bare metal, hypervisors and
  Kubernetes nodes, with typed BMaaS configuration or a free-form `config` map. Import by numeric ID.
- `hpe_morpheus_host` and `hpe_morpheus_hosts` data sources: find hosts by ID/name or list them
  with cloud, group and type filters. Existing compute-server data sources remain unchanged.
- `hpe_morpheus_host_power_state`: turn a host on or off without managing the host resource.

**Deletion warning:** `delete_options.remove_resources = true` can wipe bare-metal disks.
Unset delete flags use Morpheus defaults; review the resource documentation before destroying hosts.

### Virtual switches (MORPH-17745)

Requires **Morpheus 9.1.0 and HVM cluster layout 2.0**.

- `hpe_morpheus_virtual_switch`: manage per-cluster switches, traffic segments and host uplinks.
  Operations wait for appliance completion; unsupported changes are rejected at plan time.
  Changes to `base_type`, segment `traffic_type` or segment `mtu` replace the switch.
- `hpe_morpheus_virtual_switch` and `hpe_morpheus_virtual_switches` data sources: find or list
  a cluster's switches.
- `hpe_morpheus_cluster_available_nics`: discover spare host NICs for uplinks.

### Host profiles (MORPH-17747)

Requires **Morpheus 9.1.0**.

- `hpe_morpheus_host_profile`: manage storage, system and baseline package settings through typed
  configuration blocks. The built-in default profile cannot be updated or deleted.
- `hpe_morpheus_host_profile` and `hpe_morpheus_host_profiles` data sources: read or list profiles.
- `hpe_morpheus_host_profile_compliance`: read compliance for a cluster or individual host.
- `hpe_morpheus_cluster.host_profile_id`: attach or detach a profile without replacing the cluster.
  Do not configure NTP both in the profile and in `config_hvm.ntp1`/`ntp2`.

### IP reservations (MORPH-15704)

`hpe_morpheus_network_pool_ip` reserves a specific or automatically allocated IP address from a pool;
destroy releases it. Import using `<network_pool_id>:<id>`. Its data source finds reservations by ID,
IP address or hostname. Supports built-in Morpheus and Infoblox-backed pools.

### Software-defined networking (MORPH-12796)

Adds HPE VM Essentials SDN support using the HPE Morpheus SDN plugin and Juniper CN2:

- `hpe_morpheus_network_server`: register controller integrations, including `config_juniper_sdn`.
- `hpe_morpheus_network_floating_ip`: allocate and release floating IPs. Singular and plural data
  sources read them by ID/address or filters; plural lookups include every page.
- `hpe_morpheus_network`: create `juniperSdn` networks and expose their controller `unique_id`.
  Changes to SDN networks require replacement.
- `hpe_morpheus_network_router`: configure SDN logical and BGP routers using `config_juniper_sdn`
  and `config_juniper_bgp`. BGP passwords are write-only. Renaming an SDN router replaces it.
- `hpe_morpheus_load_balancer`: configure SDN load balancers with `config_juniper_sdn`.
- `hpe_morpheus_load_balancer_monitor`: configure HTTP health checks through `config.http_*`.
  Removed fields or blocks clear the corresponding settings (MORPH-21017).

See `examples/e2e/morpheus-sdn-hvm`. Floating-IP attachment and SDN security groups are not included.

### Cluster layout discovery (MORPH-17748)

`hpe_morpheus_cluster_layouts` lists all layouts with regex filters for name, code, cluster version,
compute version and provision type. Use an anchored version filter and `one()` to require a single
match. The cluster-layout resource also exposes read-only `cluster_version`; custom layouts cannot
set it through the API.

## New function

`provider::hpe::morpheus_sha512_crypt(password, salt, rounds)` produces deterministic Linux password
hashes for cloud-init without an external command or appliance connection (MORPH-20062).
Requires **Terraform 1.8 or later**. Salt and rounds are explicit; hashes may remain in Terraform
state even when marked sensitive. A compatibility round count is not a security recommendation.

## Improvements

- **Local image uploads:** `hpe_morpheus_image` accepts `file_path` and optional `file_sha256`
  instead of `url`, updating files without replacing the image ID (MORPH-20059). Removing
  `file_path` stops management without deleting content. File management removes other files;
  replacing a same-name file deletes it before upload, so failure can leave no usable image.
  Remote drift checks compare filename and size, not checksums.
- **HVM host placement:** instance `config_hvm.placement_strategy` (`auto`, `failover`, `pinned`)
  and `preferred_host_id` control host preference and migration (MORPH-15716). Set `auto` to release
  a preference; omitting the attributes does not clear it. Pins outrank affinity rules. Migration
  waits for completion, but running VMs on local storage must be powered off before moving.
- **Local storage buckets:** `base_path` enables `provider_type = "local"`; path updates do not
  move existing files. `default_virtual_image_target` selects the default image store, and
  omitting it preserves the current setting. Omitted `bucket_name` values no longer cause drift
  for local/NFS buckets (MORPH-20058).
- **HVM cluster networking:** layout 2.0 supports virtual-switch, DNS, NTP and proxy settings.
  `virt_switch_name` changes replace the cluster; other settings update in place through Morpheus's
  daily reconciliation. Clearing a value does not itself undo it on hosts (MORPH-17748).
- **HVM networks:** standard, private and data networks can reference virtual switches. Data-network
  creation waits for the segment's host interface; switch updates preserve segment IDs to avoid
  unnecessary network replacements (MORPH-18378).
- **Network pool ranges:** `ip_address_ranges` manages every range by ID, preserving reservations
  during address changes. Removing a range deletes it; failures identify the affected range.
  Legacy `ip_ranges` updates are refused on multi-range pools to prevent data loss (MORPH-15713).
- **Appliance settings:** automatic state upgrade, write-only credentials, in-place registration
  changes and additional password-policy, session, retention, Twilio and sync settings. Only changed
  settings are sent; omitted settings keep their appliance values. External credential changes are
  detected where Morpheus reports a hash; Twilio tokens have no such drift detection.
- **Backup settings:** automatic state upgrade, `retention_count`, changed-settings-only updates
  and explicit errors when Morpheus rejects or ignores a value. `backup_appliance = true` requires
  the master tenant.
- **OpsRamp:** policies gain `included_clients` targeting; clients gain log/trace monitoring and
  accept additional addon names; service maps gain validated `metric_criteria` for critical alerts.

## Resolved issues

### State and secrets

- **Instance tags:** `tags` manages only configured tags; new `tags_all` reports every tag.
  Morpheus-added tags no longer fail applies or cause drift, and updates preserve unmanaged tags.
  Import populates only `tags_all`; changed or removed managed tags still appear as drift
  (MORPH-20973).
- **Cluster credentials:** resource imports and data-source reads exclude tokens, kubeconfigs and
  other credential keys from `config`. Previously imported credentials require removing the
  resource from state and re-importing it; user-configured secrets in free-form `config` are still
  stored in state (MORPH-19991).
- **Integration secrets:** Ansible Tower, Ansible, Git, ServiceNow, Puppet, Chef and vRO integrations
  no longer show perpetual password/token/key diffs. Computed hash attributes detect external
  changes; configured secrets remain in state (MORPH-20064).
- **Resource pool groups:** the owning tenant no longer causes perpetual `tenant_ids` drift;
  explicitly configured owners and changes to shared tenants remain tracked (MORPH-8207).
- **Terraform blueprints:** HCL, JSON and repository sources now report empty `spec_template_ids`
  instead of leaving them unknown and planning an update on every run.
- **Load balancers:** importing an NSX-T or SDN load balancer without `type_code` no longer plans
  replacement; the type is inferred or read back.

### Operations and lookups

- **Instance power state:** stop/start now powers the underlying servers off/on and waits for their
  power state, rather than trusting the instance's service status. Suspend is unchanged.
- **Delete polling:** clusters, images, tasks, plugins and OS types retry transient connection and
  HTTP 5xx errors. Six consecutive failures end the operation; authentication refusals and
  certificate errors still fail immediately.
- **Datastores:** failed creates explain unresolved resource-pool/storage-server IDs. BMaaS
  validation accepts IDs supplied by data sources, and the example resolves IDs by name.
- **Service plans:** removing `max_disks` clears the limit rather than retaining it or imposing
  a zero-disk limit (MORPH-17990, MORPH-18341).
- **Compute-server lookups:** appliances with external Kubernetes clusters no longer fail because
  of non-standard statistics timestamps.
- **Network-server lookups:** hidden cluster network servers resolve by name or ID (MORPH-20649).
- **Affinity groups:** groups can be created with members on Morpheus 9.1. Empty creates are rejected
  at plan time; member-managed groups can be bootstrapped with `servers`, then omit it. Destroying
  the last member leaves it in place with a warning so group teardown can finish
  (MORPH-20061, MORPH-20083). Do not manage membership through both `servers` and member resources.

## Documentation and testing

- Corrected service-plan IDs/price-set descriptions and image data-source memory/disk units (GB).
  Clarified licence-key and plugin guidance without changing behaviour.
- Added Git, Ansible, Active Directory and SAML acceptance coverage; replaced appliance-specific
  test IDs with configurable fixtures. Instance power-state tests now provision their own VM.
- Unit-test runs now include every package; refreshed the bundled Morpheus SDK.

## Known issues

- On Morpheus 9.1, renaming and deleting a VMware cloud affinity group can leave its DRS rule behind.
  Avoid renaming groups that will be destroyed (MORPH-20098, fixed in Morpheus 9.2).
- Cluster namespace renames require replacement. HKS HVM cluster destroy may report an error after
  successful deletion.
- Instance layouts may require a specific volume count; before Morpheus 8.0.11, put the root first.
- Retry authentication after an intermittent Morpheus HTTP 500.
- NFS datastore creation can remain in `provisioning` when its server/share is inaccessible.
  Remove dependent resources before retrying deletion.
- Sub-tenant role imports cannot recover cloud permissions hidden by the API.
