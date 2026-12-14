---
page_title: "Actions"
subcategory: "Guides"
---

## What This Guide Covers

Actions are operations a provider offers that are not resources: they do
something on the appliance but own nothing, so there is nothing to create,
read or destroy. The HPE provider has two, both refreshes of something
Morpheus otherwise syncs on its own schedule:

- [`hpe_morpheus_cloud_refresh`](../actions/morpheus_cloud_refresh) — sync a cloud now.
- [`hpe_morpheus_integration_refresh`](../actions/morpheus_integration_refresh) — sync an integration now: a Git repository's new commits, an automation server's inventory.

Both wait for the sync they start by default, so what follows in the same
apply sees its result.

Actions are a Terraform **1.14** feature. An older Terraform rejects the
`action` block, and the provider's actions are simply absent from it.

## Declaring an action

An `action` block names the action type and a label, and configures the
action in a `config` block:

```terraform
action "hpe_morpheus_integration_refresh" "automation" {
  config {
    integration_id = hpe_morpheus_integration_git.automation.id
  }
}
```

The block alone does nothing: an action runs when it is **invoked** or
**triggered**.

## Invoking an action on demand

`terraform apply -invoke` runs one action and nothing else — no resource is
created, changed or destroyed, and the state is not touched:

```shell
terraform plan  -invoke=action.hpe_morpheus_integration_refresh.automation
terraform apply -invoke=action.hpe_morpheus_integration_refresh.automation
```

This is the day-two use: the repository behind a Git integration has new
commits and the tasks should see them now, rather than after the next
periodic sync. The action reports its progress as it runs and fails if the
sync does, so an automation that runs it learns the outcome.

## Triggering an action from a resource

A resource's `lifecycle.action_trigger` runs actions on the resource's
lifecycle events — `before_create`, `after_create`, `before_update`,
`after_update`, `before_destroy`, `after_destroy`:

```terraform
resource "hpe_morpheus_integration_git" "automation" {
  name           = "automation"
  url            = "https://github.com/example/morpheus-automation.git"
  default_branch = "main"

  lifecycle {
    action_trigger {
      events  = [after_create, after_update]
      actions = [action.hpe_morpheus_integration_refresh.automation]
    }
  }
}
```

Here the repository is refreshed as soon as the integration is created or
changed, before anything that depends on the integration is applied. The
resource and the action need not come from the same part of the provider:
`hpe_morpheus_integration_git` is one of the provider's older resources,
and the trigger works all the same, because Terraform evaluates it.

Two things to know about triggers:

- **A trigger fires on the resource's events, not on what the resource
  points at.** `after_update` on the Git integration fires when the
  integration itself changes in the plan — its URL, branch or settings —
  not when the repository gains a commit. For that, invoke the action on
  demand, or trigger it from something that does change with the content:
  a `terraform_data` resource whose `input` is the commit being deployed,
  for example (see the
  [integration refresh](../actions/morpheus_integration_refresh) page).
- **`on_failure`** says what a failed action does to the apply: `halt`
  (the default) stops it with an error, `continue` reports a warning and
  carries on, `taint` stops it and marks the resource for replacement.

## Waiting, or not

Each refresh action takes `wait` (default `true`) and `timeout` (default
`"10m"`). Waiting means polling the object until it reports a status
recorded after the refresh that is not `syncing`; an `error` status fails
the action with the appliance's message. With `wait = false` the action
returns as soon as the refresh is queued — right for a long cloud sync
nothing in the apply depends on.
