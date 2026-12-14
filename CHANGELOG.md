# v2.4.0 Release Notes

## Support

Bug fixes and features ship in the next release; upgrade before reporting issues. Security fixes
may be backported to the final release of the previous major version at the maintainers' discretion.
This policy also applies to tfmigrator. HPE supports Morpheus functionality; OpsRamp support is
best-effort. Earlier releases are in [HISTORY.md](./HISTORY.md).

## Breaking changes

### Budget periods

`hpe_morpheus_budget` requires either `year` or both `start_date` and `end_date`, never all three.
Previously, setting all three silently used `year`; it now fails at plan time.

- **Keep the current period:** remove the dates. This plans no change.
- **Use a custom period:** remove `year`. The next apply changes the period to the dates supplied.
  Use valid `YYYY-MM-DD` dates spanning exactly 1, 2 or 3 whole years, from the first day of a month
  to the last day of a month. Validation applies even without `costs`.
- **Specify a period:** omitting both forms now fails at plan time instead of during apply.

## Deprecations

For the `hpe_morpheus_images` data source, replace `labels` with `labels_set` and `all_labels` with
`all_labels_set`. The new string sets support multiple labels: `labels_set` matches any supplied
label; `all_labels_set` requires all of them. The old single strings still work with a deprecation
warning but will be removed in a future release. Each old argument conflicts with its replacement.
Changing `labels = "gold"` to `labels_set = ["gold"]` plans no change.

## New actions and data sources

### Cloud and integration refresh actions (MORPH-21069)

Requires **Terraform 1.14 or later**. Both actions run a sync outside Morpheus's normal schedule
and, by default, wait for completion, report progress and fail if the sync fails. Cloud `daily`
and `costing` modes return once queued; they do not wait for the background job's outcome.

- `hpe_morpheus_cloud_refresh`: sync a cloud's inventory using `cloud_id`, or queue its `daily`
  inventory or `costing` invoice job with `mode`. Costing also accepts `period` and `rebuild`.
- `hpe_morpheus_integration_refresh`: sync an `integration_id`, such as a Git repository's commits
  or an automation server's inventory.

Run `terraform apply -invoke=action.<type>.<name>` or use `lifecycle.action_trigger` on a resource,
including older provider resources. Triggers respond to changes in that resource, not the objects
it references. See the *Actions* guide.

### `hpe_morpheus_guidance_recommendations` (MORPH-21064)

Lists savings and utilisation recommendations: shutdown, resize, host/datastore capacity, host
balancing, reservations and orphaned resources, using the thresholds managed by
`hpe_morpheus_setting_guidance`.

- Reads every page or fails rather than returning partial results. Community-licensed appliances
  serve only the first page, which can prevent a complete read.
- Filters `type`, `severity` and `state` on the appliance; filters `cloud_id` after reading.
  The default state is open; `processed`, `ignored` and `any` select other states.
- Returns a stable ID-ordered list with type, severity, state, proposed action, estimated saving,
  currency, resource and cloud.

The guidance-settings resource documentation also clarifies that destroy only forgets Terraform
state: appliance thresholds remain unchanged because the API cannot reset them.

### `hpe_morpheus_instances`

Discovers instances by criteria for use in other resources or `for_each`. Results follow the names
and nesting of `hpe_morpheus_instance`, covering identity, status, placement (cloud/group/cluster),
type, layout, plan, owner, labels, tags and server/container IDs. They exclude per-container detail,
interfaces, volumes, controllers, environment variables and configuration.

- **Server-side filters:** `instance_id`, `uuid`, `cloud_id`, `group_id`, `plan_id`, `server_id`,
  `parent_server_id`, `container_id`, `instance_type`, `instance_category`, `plan_code`, `plan_name`,
  `status`, `environment`, `agent_installed`, `created_by_id`, `phrase`, `description`, `last_updated`,
  and the `expire_*` / `shutdown_*` ranges. `labels` matches any supplied label; `all_labels` requires
  all. `show_deleted`, `deleted`, `instance_level`, `include_system`, `include_tenants` and `tenant_id`
  control the scope of the read.
- **Client-side regex filters:** `filter` blocks match `name`, `display_name`, `description`,
  `status`, `environment`, `host_name`, `uuid`, instance type, layout, plan, cloud, group, cluster,
  tenant or creator. These filters generally download all server matches on each refresh. A single
  `name` regex beginning with a literal narrows the server read unless `phrase` is explicitly set.
- **Unordered results:** `instances` is a set because server paging uses a non-unique key.
  Use `one()` when exactly one match is expected.

Unlike the singular data source's API-backed `name` lookup, which matches the display name when
present, regex filters on `name` or `display_name` can find instances whose two names differ.

### `hpe_morpheus_setting_guidance`

Reads guidance thresholds for shutdown and CPU/memory right-sizing without managing them. This
singleton takes no arguments and exposes the resource's eight threshold attributes as read-only,
preserving null values. Reading requires the same *Guidance Settings* role permission as writing.

## Improvements

### Clusters: external Kubernetes registration (MORPH-20060)

`hpe_morpheus_cluster.config_external_kubernetes` registers an existing Kubernetes cluster using
cluster type `external-kubernetes-cluster` and a layout with provision type `external`.

- Set `api_url` and a bearer token (`api_token_wo`) and/or kubeconfig (`service_access_wo`). The
  credentials are write-only, requiring **Terraform 1.11 or OpenTofu 1.11 or later**, and never enter
  state or plan output through this block.
- Import by numeric cluster ID restores the URL and service plan, not credentials. Secrets supplied
  through generic `config` still enter state; use the typed block instead. The v2.3.0 credential
  protection (MORPH-19991) excludes API credential keys from data-source reads and warns about
  credentials in previously imported state; it does not sanitize historical state versions.
  Import without credential digests assumes configured credentials are already applied until an
  update records them. To detect differences immediately, import with digests of the credentials
  already registered, using the syntax in the cluster resource documentation.
- Changing the block replaces the registration: Morpheus cannot update its endpoint or credentials.
  External credential changes produce a warning on the next plan, detected by digest, not value.
- Destroy only unregisters the cluster. Kubernetes and its workloads remain running.

### Clusters: HVM 2.0 in-place host management (MORPH-20612)

For HVM 2.0 **Manual-layout clusters with `config_hvm` configured**,
`hpe_morpheus_cluster.server.ssh_hosts` now manages hosts **in place** rather than replacing the
cluster. Other cluster types, or switching to generic `config`, retain host-change replacement.

- **Add, remove and rename:** new entries convert existing machines into hypervisors through Add
  Worker, using the cluster's SSH settings, service plan and `config_hvm`. Removal unregisters the
  host from the cluster and Morpheus but keeps the machine; changing `name` renames it. Managed hosts
  removed outside Terraform are added back.
- **Import:** import existing Manual clusters by ID, recovering host membership and shared bootstrap
  settings without passwords. Inconsistent per-host settings are rejected rather than guessed;
  an unchanged imported configuration does not replace the cluster.
- **Unmanaged hosts:** external additions remain in place, appear in `server.ssh_hosts_all` and
  trigger a warning on every plan. `remove_unmanaged_nodes` makes the configured set authoritative
  and rejects applies that both add and remove hosts. Removing the entire managed-host
  configuration is also rejected.
- **Safe removal:** requires a master-tenant user assigned only the built-in System Admin role,
  full inventory access, complete host/child-VM listings and unambiguous server identity. Underlying
  resources are preserved; removal waits for the specific server record to disappear. All guests,
  including powered-off VMs, must leave. `evacuate_hosts_on_removal` (default off) uses maintenance
  and migration to empty the host. Failed evacuation keeps the host but does not undo migrations;
  removing the last host is refused.
- **SDN:** additions wait for plugin registration with the controller. A pre-flight alarm or timeout
  fails the apply, leaving the host for plugin recovery. Removals allow a quiet period for plugin
  offboarding. Membership changes are blocked during plugin operations or while members are
  unregistered.

Failed provisioning diagnostics link to authenticated appliance history, not potentially sensitive
script output. The new *HVM 2.0 Clusters: Create, Adopt and Manage Hosts* guide covers preparation,
adoption, scaling, SDN and refusal messages; `hpe_morpheus_host` guidance for `mvm` points here.

### Clusters: HKS on existing machines (MORPH-21288)

`hpe_morpheus_cluster.config_hks` creates HPE Kubernetes Service clusters over SSH using existing
masters and workers by IP address. It supports **Manual** standard, HA, Hybrid and Hybrid HA layouts.

- Configure pod/service CIDRs, registry integration, an air-gap image server and the API load
  balancer required by Hybrid HA. The layout determines master/worker counts and supported options,
  validated at plan time. Configure SSH, LVM, the data device and new `server.software_raid_enabled`
  on `server`. Destroy keeps the machines.
- Changing `config_hks.manual.worker_hosts` adds/removes workers **in place**; other changes to the
  block replace the cluster. Workers join before any removals; departing workers are cordoned and
  drained first.
- External workers remain in place, appear in `worker_hosts_all` and trigger a warning on every
  plan. `remove_unmanaged_nodes` (default `false`) instead plans and applies their removal, making
  configured membership authoritative. It rejects simultaneous additions and removals to avoid
  mistaking a configured host's alternative address for two different hosts.

### Clusters: clearer host plans

`worker_hosts_all` (HKS) and `server.ssh_hosts_all` (HVM 2.0) now show planned additions, removals and
renames instead of making the whole list unknown. Unrelated updates leave the lists unchanged;
`cpu_placement_mode` is read from the appliance rather than becoming unknown.

If membership changes outside Terraform between plan and apply, apply records the planned list
with a warning; the next refresh exposes the drift. Configured membership mismatches remain errors.
Unknown host addresses defer membership checks and leave the list unknown; HKS previously rejected
these plans. Host identity checks account for alternative addresses.

### Cypher secrets: object mode and write-only values (MORPH-21043, MORPH-21127)

`hpe_morpheus_cypher_secret` and its data source move to the plugin framework. Existing `key`,
`value`, `ttl` and `id` state loads unchanged, without manual migration or replacement.

- **Object mode:** `value_json` stores each JSON object field as a separate secret entry. The data
  source reads it as `value_json`; key order and whitespace differences do not cause updates.
- **Write-only values:** `value_wo` and `value_json_wo` never enter state. Set exactly one of the four
  value attributes. A private SHA-256 digest detects configuration changes and external drift;
  either plans an in-place write of the configured value. `write_only_revision` records writes.
- **Import:** use the secret key to populate `value` or `value_json` in state; matching configuration
  plans no change. A write-only configuration adopts the secret with one write, or use
  `<key>#value_wo=<sha256 hex>` (string) or `<key>#value_json_wo=<sha256 hex>` (object) with the
  configured value's digest to keep it out of state from import.
- **Updates and errors:** value and `ttl` changes now update in place instead of destroying and
  recreating the secret. A 404 during read-back after writing reports the path as an error instead
  of losing root state and causing an inconsistent-result failure that required manual cleanup.
  Deleted secrets and expired leases are still recreated on the next apply.

`hpe_morpheus_cypher_tfvars` is unchanged.

### Budgets: amounts, forecasts and custom periods (MORPH-21061, MORPH-21060, MORPH-21062)

- **Amounts:** `hpe_morpheus_budget.costs` takes decimal amounts in interval order: one per year for
  `interval = "year"`, four per year for `quarter`, twelve per year for `month`. Plan validation
  requires one amount per interval; a single value is not spread across intervals. Amounts use the account's
  currency; `currency`, `total_cost` and `average_cost` are computed.
- **Clearing amounts:** creating without `costs` sets no amounts. Removing it later preserves
  existing amounts; set explicit zeros to clear them.
- **Forecasts:** `forecast_type_id` selects a model; removing a managed value clears it. Imported or
  pre-upgrade models are preserved when configuration omits it. Import with a configured model
  plans one in-place update to record that configuration: matching values change no settings,
  differing values are applied, and later removal can clear the model.
- **Custom periods:** `start_date` and `end_date` are now sent and read back rather than silently
  ignored. See [Budget periods](#budget-periods) for validation and migration requirements.
- **Data source:** `hpe_morpheus_budget` moves to the plugin framework and returns scope, period,
  interval, amounts, forecast model, currency, totals and per-interval budgeted/spent `intervals`.
  Spent amounts preserve decimals.

### Prices and financial lookups (MORPH-21063)

`hpe_morpheus_price` and `hpe_morpheus_price_set` data sources move to the plugin framework and
support lookup by `id`, `name` or `code`, returning more than the former identity-only fields:

- **Prices:** type, unit, amount, custom amount, markup, cost, currency, charging rule, volume type,
  datastore, platform and software.
- **Price sets:** type, unit, cloud/resource-pool/tenant scope and member prices, including ownership
  through `tenant_id`.

Budget, price and price-set name/code lookups read every page and report ambiguous matches with
IDs. Price and price-set lookups prefer active records over deactivated duplicates; inactive-only
matches are now found too. Missing numeric IDs now error instead of returning empty attributes.

### Users and group integrations (MORPH-21066, MORPH-21067)

- `hpe_morpheus_user.enabled` disables/re-enables accounts in place. It has no default: new users
  are enabled, but existing or imported disabled accounts stay disabled unless explicitly enabled.
  Disabling the provider's own user is refused because Morpheus invalidates that user's tokens.
- `hpe_morpheus_group` adds `dns_integration_id`, `cmdb_integration_id`,
  `change_management_integration_id`, `service_registry_integration_id`,
  `config_management_integration_id` and `cmdb_discovery`. Removing an integration ID clears it.
  `cmdb_discovery` has no default and preserves the appliance setting unless configured. Integration
  settings are sent only when one changes; unrelated updates leave appliance configuration alone.

**Upgrade warning:** existing group integrations are read into state. Omitting their IDs from
configuration plans to **remove** them; add the IDs before the first apply to preserve them.
Changing or clearing `dns_integration_id` detaches only Microsoft DNS or Consul integrations.
Other DNS types must be removed in Morpheus.

### Service plans: visibility, permissions and settings (MORPH-21065)

`hpe_morpheus_service_plan` adds:

- `visibility`: `public` (default) or `private`; sub-tenant-created plans are always private.
  `tenant_ids` grants access to private plans; removing it clears those grants. The provider's own
  tenant always has access and is not listed. Only the master tenant can set `tenant_ids`;
  other tenants cannot read them and are rejected at plan time.
- `resource_permissions`: provisioning/reconfiguration access through `all = true` or `group_ids`.
  Omitting the block on create allows all groups. Within a configured block, `all` defaults to false
  and `group_ids` to none; an empty block allows no groups. Removing the block preserves permissions.
- `region_code` (cleared when removed), `max_gpus` and `custom_max_data_storage`. Imported or
  pre-upgrade region/customizable-volume settings are preserved when omitted.
- `last_updated`: computed appliance update time, shown as known after apply during updates.
- `editable`: create-only; changing it replaces the plan. With `editable = false`, the provider
  rejects changes Morpheus would ignore and identifies the locked attributes.

**After import or upgrade:** configuring `region_code`, `tenant_ids`, `max_disks` or `price_set_ids`
plans one in-place update to record managed values. Matching values are re-sent without changing
settings; differences are applied. Later removal then clears them, instead of silently retaining
values or tenant access.

### Image lookup

`hpe_morpheus_image` name lookups now consider all images, not just user uploads. Use `filter_type`
with `User` (previous behaviour), `Synced` or `System` to narrow results; it is ignored with `id`.
Ambiguous-name errors list matching IDs so you can choose a type or look up by ID.

## Bug fixes

- **Slow HKS worker removal:** instead of re-queuing every three minutes during a drain, the provider
  checks cluster history and waits about 15 minutes per worker. It adopts removals already running
  when apply starts and retries only after an attempt finishes without removing the worker. After
  exhausting attempts, the error includes the worker's last removal step.
- **Cluster LVM:** `server.lvm_enabled = true` now works for every cluster type, including
  single-volume hosts. The API receives `on`; the Terraform attribute remains boolean.
- **Service-plan memory ranges (MORPH-21130):** `config_ranges.min_memory` and `max_memory` stay in
  bytes, but requests now convert to the appliance version's expected `memory_size_type` unit.
  This fixes Morpheus 9.1 inconsistent-result failures caused by multiplying byte values by 1 MiB.
  Reads remain in bytes; values not whole in the selected unit are rejected because 9.1 cannot
  store them.
- **Cloud empty strings (MORPH-21042):** configured `""` values for configuration-map attributes
  such as `appliance_url`, `data_center_name`, `external_id` and `keyboard_layout` stay `""` on read.
  Omitted values remain null, preventing inconsistent-result errors on create/update.
- **Service-plan empty ranges (MORPH-21044):** an all-empty `config.ranges` object left by a UI edit
  reads as null when `config_ranges` is absent, preventing apply errors and unresolvable diffs.
  Non-empty ranges are unchanged; explicitly configured blocks remain blocks even if all members
  are null.
- **Script-task Git repositories (MORPH-21045):** `hpe_morpheus_task_shell_script` and
  `hpe_morpheus_task_powershell_script` require `repository_id` for `source_type = "repository"` at
  plan time. Before create/update, unknown repositories produce available-repository guidance or
  a prompt to add a Git integration, rather than a bare HTTP 500. If listing repositories is
  inaccessible, validation is skipped with a warning. Other source types still ignore
  `repository_id`, now with a warning. Use a Git integration's repository ID, not its integration ID.

## Documentation and dependencies

- Added a scheduled-email-report guide: a script task produces a report, an email task receives
  its output through operational-workflow task results, and a job runs it on an execute schedule.
- Affinity-group docs (`hpe_morpheus_cloud_affinity_group`, `hpe_morpheus_cluster_affinity_group`)
  clarify that omitted `affinity_type` uses `KEEP_SEPARATE`; set `KEEP_TOGETHER` explicitly.
- The Cypher object-mode example now reads its password from a sensitive variable.
- Updated `terraform-plugin-sdk/v2` to 2.41.1, `hcl/v2` to 2.25.0 and `golang.org/x/text` to 0.44.0;
  refreshed the bundled Morpheus SDK.

## Known issues

Carried forward from v2.3.0; not independently revalidated for this release.

- On Morpheus 9.1, renaming and deleting a VMware cloud affinity group can leave its DRS rule behind.
  Avoid renaming groups that will be destroyed (MORPH-20098, fixed in Morpheus 9.2).
- Cluster namespace renames require replacement. HKS HVM cluster destroy may report an error after
  successful deletion.
- Instance layouts may require a specific volume count; before Morpheus 8.0.11, put the root first.
- Retry authentication after an intermittent Morpheus HTTP 500.
- NFS datastore creation can remain in `provisioning` when its server/share is inaccessible.
  Remove dependent resources before retrying deletion.
- Sub-tenant role imports cannot recover cloud permissions hidden by the API.
