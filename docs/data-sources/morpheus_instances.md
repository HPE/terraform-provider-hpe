---
page_title: "hpe_morpheus_instances Data Source - terraform-provider-hpe"
subcategory: "Morpheus"
description: |-
  
---
# hpe_morpheus_instances (Data Source)



Finds instances and returns a summary record for each — the instance's identity, status,
placement (cloud, group, cluster), type, layout, plan, owner, labels and tags, and the ids
of its servers and containers. Its usual purpose is discovery: resolving the instances that
match some criteria so another resource or a `for_each` can act on them.

Each element carries the fields [`hpe_morpheus_instance`](instance) reports, under the
same names and nesting, less the per-container detail, interfaces, volumes, controllers,
environment variables and configuration. Read the singular data source by `id` for those.

`instances` is a set: it has no order and cannot be indexed. Ordering is not offered
because the server pages by a non-unique key, so a stable order cannot be promised; use
`one()` when exactly one match is expected, or sort the ids to pick one deterministically.
`filter` values are Go regular expressions ([RE2 syntax](https://github.com/google/re2/wiki/Syntax)).

~> **Narrow this data source server-side.** Every instance the server-side arguments admit
is downloaded before anything else happens, and Terraform performs the read on refresh,
plan and apply alike. Reach for at least one of the server-side arguments below before
relying on `filter` blocks.

## What narrows the download

The arguments in the first group are passed to the API, so they reduce what is fetched.
Everything else is applied by the provider afterwards, on whatever the first group
returned.

| Argument | Applied | Effect on the download |
|---|---|---|
| `instance_id`, `uuid` | server-side | Smallest possible read. Prefer them when the identifiers are known. |
| `cloud_id`, `group_id`, `plan_id`, `server_id`, `parent_server_id`, `container_id` | server-side | Placement. Usually the most effective. |
| `instance_type`, `instance_category`, `plan_code`, `plan_name` | server-side | What the instance is. |
| `status`, `environment`, `agent_installed`, `created_by_id` | server-side | |
| `phrase`, `description` | server-side | Substring of the name; `like` on the description. |
| `labels`, `all_labels` | server-side | |
| `last_updated`, the `expire_*` and `shutdown_*` ranges | server-side | |
| `show_deleted`, `deleted`, `instance_level`, `include_system`, `include_tenants`, `tenant_id` | server-side | Widen or scope the read rather than narrow it. |
| `filter` blocks | **client-side** | **Usually no effect on the download** — see below. |
| `sort`, `direction` | server-side | Affect page order only, not volume. |

!> A configuration using only `filter` blocks downloads **every** instance the caller can
see before the first block is evaluated. The blocks are worth having — they take regular
expressions, which the API cannot — but they are a way to express a match, not usually a
way to fetch less.

-> **One exception.** A single-valued `filter` block on `name` whose expression *starts
with a literal* is used to narrow the fetch as well: `^web-`, `web.*01` and `^db[0-9]`
contribute `web-`, `web` and `db` respectively, and the server is asked for names
containing that. Expressions that begin with a pattern — `.*web`, `[a-z]+`, or an
alternation such as `web|db` — offer nothing to narrow with, and every instance is
fetched. Setting `phrase` yourself always takes precedence.

-> There is deliberately no top-level `name` argument. The API's name match is a SQL `like`,
which would sit beside a `filter` block that takes regular expressions — two pattern syntaxes
on one data source. Use `phrase` for a case-insensitive substring of the name, or a `filter`
block on `name` or `display_name` for a regular expression.

## Choosing between this and `hpe_morpheus_instance`

Use the singular [`hpe_morpheus_instance`](instance) to read one known instance in full: it
returns the containers, interfaces, volumes and configuration this data source omits.

Use this data source to discover instances — by placement, type, status, label or a name
pattern — and to work with the set that results.

## Example Usage

```terraform
# Narrow server-side wherever possible. Every instance the arguments admit is
# fetched before the provider does anything with it, and on a large estate
# that is expensive: it happens on every plan and every apply.
#
# instance_id is the cheapest read of all when the ids are already known.
data "hpe_morpheus_instances" "known" {
  instance_id = [94, 95]
}

# The server-side arguments combine: an instance must satisfy all of them.
# cloud_id, group_id, status, environment and instance_type are exact matches
# applied by the API; phrase is a case-insensitive substring of the name.
data "hpe_morpheus_instances" "running_in_cloud" {
  cloud_id = 3
  status   = "running"
}

# Filter blocks are applied by the provider once the matching instances have
# been fetched, so they can express patterns the API cannot. Values are Go
# regular expressions and are unanchored, so anchor them when that is what you
# mean.
#
# Combine them with the server-side arguments rather than relying on them
# alone: the arguments decide how much is fetched, the blocks only decide what
# survives. A single-valued filter on name that starts with a literal is the
# one block that also narrows the fetch.
data "hpe_morpheus_instances" "by_name" {
  cloud_id = 3

  filter {
    name   = "name"
    values = ["^web-"]
  }

  filter {
    name   = "status"
    values = ["running"]
  }
}

# The ids of the matching instances. instances is a set, so it cannot be
# indexed; sort the ids to pick one deterministically, or use one() when
# exactly one match is expected.
output "instance_ids" {
  value = sort([for instance in data.hpe_morpheus_instances.by_name.instances : instance.id])
}
```

<!-- schema generated by tfplugindocs -->
## Schema

### Optional

- `agent_installed` (Boolean) Filter on whether the Morpheus agent is installed on the instance's servers. `true` returns only instances with the agent, `false` only those without it.
- `all_labels` (Set of String) Filter by label, requiring every label given to be present rather than any. Given together with `labels`, both must hold.
- `cloud_id` (Number) Filter by cloud ID. Only instances in this cloud are returned.
- `container_id` (Set of Number) Filter by container ID. Returns the instances that own any of the given containers.
- `created_by_id` (Number) Filter by the ID of the user who created the instance.
- `deleted` (Boolean) Return only instances that are pending removal — an instance whose deletion is queued or awaiting approval, not one already deleted. Takes precedence over `show_deleted`.
- `description` (Set of String) Filter by description. An instance matches if its description matches any of the values.

Matching is a case-insensitive SQL `like` performed by the server, so `%` is the wildcard — `%production%`, not `.*production.*`. For pattern matching use `filter`, which takes regular expressions.
- `direction` (String) Sort direction used while paging, `asc` (the default) or `desc`.
- `environment` (String) Filter by environment, for example `dev` or `production`. Matching is exact.
- `expire_date` (String) Filter by expiry date, keeping instances whose expiry date is on or before this date (`YYYY-MM-DD`).
- `expire_date_min` (String) Filter by expiry date, keeping instances whose expiry date is on or after this date (`YYYY-MM-DD`).
- `expire_days` (String) Filter by expiry period, keeping instances whose `expire_days` is at most this value.
- `expire_days_min` (String) Filter by expiry period, keeping instances whose `expire_days` is at least this value.
- `filter` (Block Set) Filter on a field of each instance. Repeat to apply multiple filters (all ANDed together). Filter values are case-sensitive regular expressions (https://regex101.com/).

These are applied after every matching instance has been fetched, so they can express patterns the API cannot. Prefer the other arguments where they suffice: those are applied by the server and fetch less. (see [below for nested schema](#nestedblock--filter))
- `group_id` (Number) Filter by group ID. Only instances in this group are returned.
- `include_system` (Boolean) Include system-level instances, which are excluded by default. Only honoured for the master tenant.
- `include_tenants` (Boolean) Include the instances of sub-tenants alongside the current tenant's own. Requires the `admin-accounts` permission; the API refuses the request otherwise.
- `instance_category` (Set of String) Filter by the category of the instance type, for example `os` or `web`. An instance matches if its type's category is any of the values given.
- `instance_id` (Set of Number) Filter by instance ID. Returns the instances with these IDs, and is the cheapest way to fetch a known set.
- `instance_level` (String) Filter by instance level, for example `user` (the level of provisioned instances) or `system`. Matching is exact.

System instances are excluded unless `include_system` is also `true`, so `instance_level = "system"` on its own returns nothing.
- `instance_type` (String) Filter by instance type code, for example `mvm` or `ubuntu`. Matching is exact.
- `labels` (Set of String) Filter by label. An instance matches if it carries any of the labels given. Matching is case-insensitive; `%` acts as a wildcard.
- `last_updated` (String) Return only instances updated at or after this time, given in RFC 3339 format, for example `2026-01-31T00:00:00Z`.
- `parent_server_id` (Number) Filter by hypervisor host ID. Only instances with a container on a server running on this host are returned.
- `phrase` (String) Filter by a substring of the instance name, matched case-insensitively by the server.

There is deliberately no `name` argument: the API's name match is a SQL `like`, which would be a second pattern syntax beside the regular expressions `filter` takes. Use `phrase` for a substring, or `filter` on `name` or `display_name` for a regular expression.
- `plan_code` (Set of String) Filter by service plan code. An instance matches if its plan's code matches any of the values. Matching is a case-insensitive SQL `like` performed by the server, so `%` is the wildcard.
- `plan_id` (Number) Filter by service plan ID.
- `plan_name` (Set of String) Filter by service plan name. An instance matches if its plan's name matches any of the values. Matching is a case-insensitive SQL `like` performed by the server, so `%` is the wildcard.
- `server_id` (Number) Filter by compute server ID. Only instances with a container on this server are returned.
- `show_deleted` (Boolean) Include instances that are pending removal alongside the rest; they are excluded by default. Ignored when `deleted` is `true`, which returns only those instances.
- `shutdown_date` (String) Filter by shutdown date, keeping instances whose shutdown date is on or before this date (`YYYY-MM-DD`).
- `shutdown_date_min` (String) Filter by shutdown date, keeping instances whose shutdown date is on or after this date (`YYYY-MM-DD`).
- `shutdown_days` (String) Filter by shutdown period, keeping instances whose `shutdown_days` is at most this value.
- `shutdown_days_min` (String) Filter by shutdown period, keeping instances whose `shutdown_days` is at least this value.
- `sort` (String) Property the server sorts by while paging. Defaults to `name`.

It decides which records fall on which page and the order the server serves them in, so it is not inert even where the result is unordered.
- `status` (String) Filter by instance status, for example `running`, `stopped`, `provisioning` or `failed`. Matching is exact; an unknown status matches nothing.

Instances pending removal are excluded by default, so `status = "pendingRemoval"` on its own also matches nothing: pair it with `show_deleted = true`, or use `deleted = true`, which selects exactly those instances.
- `tenant_id` (Number) Filter by tenant ID: the current tenant or one of its sub-tenants. Any other ID is reported as not found. Implies `include_tenants`.
- `uuid` (Set of String) Filter by instance UUID. An instance matches if its UUID is any of the values given. Matching is exact.

### Read-Only

- `instances` (Attributes Set) The instances matching the supplied filters.

Each carries the instance's identity, status, placement (cloud, group, cluster), instance type, layout, plan, owner, labels and tags, and the ids of its servers and containers — not the per-container detail, interfaces, volumes, controllers, environment variables or configuration. (see [below for nested schema](#nestedatt--instances))

<a id="nestedblock--filter"></a>
### Nested Schema for `filter`

Required:

- `name` (String) The field to filter on. Valid names are: name, display_name, description, status, environment, host_name, uuid, instance_type_code, instance_type_name, layout_name, plan_code, plan_name, cloud_id, cloud_name, group_id, group_name, cluster_name, tenant_id, created_by_username.
- `values` (Set of String) The filter values. An instance matches the filter if the chosen field matches ANY value (regular expression).

Expressions are unanchored, so `web` matches anywhere in the value. Anchor explicitly with `^web` or `^web$` when that is what is meant.


<a id="nestedatt--instances"></a>
### Nested Schema for `instances`

Read-Only:

- `auto_scale` (Boolean)
- `cloud` (Attributes) (see [below for nested schema](#nestedatt--instances--cloud))
- `cluster` (Attributes) (see [below for nested schema](#nestedatt--instances--cluster))
- `config_group` (String)
- `config_id` (String)
- `config_role` (String)
- `connection_info` (Attributes Set) (see [below for nested schema](#nestedatt--instances--connection_info))
- `containers` (Set of Number)
- `cores_per_socket` (Number)
- `created_by` (Attributes) (see [below for nested schema](#nestedatt--instances--created_by))
- `current_deploy_id` (String)
- `date_created` (String)
- `description` (String)
- `display_name` (String)
- `domain_name` (String)
- `environment` (String)
- `environment_prefix` (String)
- `error_message` (String)
- `expire_count` (Number)
- `expire_days` (Number)
- `expire_warning_sent` (Boolean)
- `firewall_enabled` (Boolean)
- `group` (Attributes) (see [below for nested schema](#nestedatt--instances--group))
- `host_name` (String)
- `hourly_cost` (Number)
- `hourly_price` (Number)
- `id` (Number)
- `instance_context` (String)
- `instance_type` (Attributes) (see [below for nested schema](#nestedatt--instances--instance_type))
- `instance_version` (String)
- `is_busy` (Boolean)
- `labels` (Set of String)
- `layout` (Attributes) (see [below for nested schema](#nestedatt--instances--layout))
- `locked` (Boolean)
- `max_cores` (Number)
- `max_cpu` (Number)
- `max_memory` (Number)
- `max_storage` (Number)
- `name` (String)
- `network_level` (String)
- `notes` (String)
- `owner` (Attributes) (see [below for nested schema](#nestedatt--instances--owner))
- `plan` (Attributes) (see [below for nested schema](#nestedatt--instances--plan))
- `renew_days` (Number)
- `servers` (Set of Number)
- `shutdown_count` (Number)
- `shutdown_days` (Number)
- `shutdown_renew_days` (Number)
- `shutdown_warning_sent` (Boolean)
- `status` (String)
- `status_eta` (String)
- `status_message` (String)
- `status_percent` (String)
- `tags` (Attributes Set) (see [below for nested schema](#nestedatt--instances--tags))
- `tenant` (Attributes) (see [below for nested schema](#nestedatt--instances--tenant))
- `tenant_id` (Number)
- `user_status` (String)
- `uuid` (String)

<a id="nestedatt--instances--cloud"></a>
### Nested Schema for `instances.cloud`

Read-Only:

- `id` (Number)
- `name` (String)
- `type` (String)


<a id="nestedatt--instances--cluster"></a>
### Nested Schema for `instances.cluster`

Read-Only:

- `cluster_type` (Attributes) (see [below for nested schema](#nestedatt--instances--cluster--cluster_type))
- `id` (Number)
- `name` (String)

<a id="nestedatt--instances--cluster--cluster_type"></a>
### Nested Schema for `instances.cluster.cluster_type`

Read-Only:

- `code` (String)
- `id` (Number)
- `name` (String)



<a id="nestedatt--instances--connection_info"></a>
### Nested Schema for `instances.connection_info`

Read-Only:

- `ip` (String)
- `name` (String)
- `port` (Number)


<a id="nestedatt--instances--created_by"></a>
### Nested Schema for `instances.created_by`

Read-Only:

- `id` (Number)
- `username` (String)


<a id="nestedatt--instances--group"></a>
### Nested Schema for `instances.group`

Read-Only:

- `id` (Number)
- `name` (String)


<a id="nestedatt--instances--instance_type"></a>
### Nested Schema for `instances.instance_type`

Read-Only:

- `category` (String)
- `code` (String)
- `id` (Number)
- `image` (String)
- `name` (String)


<a id="nestedatt--instances--layout"></a>
### Nested Schema for `instances.layout`

Read-Only:

- `id` (Number)
- `name` (String)
- `provision_type_code` (String)
- `provision_type_id` (Number)


<a id="nestedatt--instances--owner"></a>
### Nested Schema for `instances.owner`

Read-Only:

- `id` (Number)
- `username` (String)


<a id="nestedatt--instances--plan"></a>
### Nested Schema for `instances.plan`

Read-Only:

- `code` (String)
- `id` (Number)
- `name` (String)


<a id="nestedatt--instances--tags"></a>
### Nested Schema for `instances.tags`

Read-Only:

- `name` (String)
- `value` (String)


<a id="nestedatt--instances--tenant"></a>
### Nested Schema for `instances.tenant`

Read-Only:

- `id` (Number)
- `name` (String)
