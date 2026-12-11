---
page_title: "tfmigrator: Migrating Shared Modules"
subcategory: "Migration"
---

## What This Guide Covers

Use this guide when two or more Terraform configurations use the same remote module and
you want to migrate them to the HPE provider **without giving each deployment its own
permanent copy of the module**. It applies to fetched git and registry modules; the worked
example uses a git module and release tags.

The [main tfmigrator guide](./tfmigrator_migration.md) covers installation, credentials and
migrating one configuration. This guide adds the steps needed to review and publish a
shared module safely.

-> This workflow covers modules called directly from roots. Modules that themselves call
other modules are not supported end to end yet; see [Nested modules](#nested-modules).

### A few terms

| Term | Meaning in this guide |
| --- | --- |
| **Root configuration** (or **root**) | The directory where you run Terraform for one deployment, with its own state. The example uses `root-a` and `root-b`. |
| **Module call** | A `module` block in a root, such as `module "target"`. Its name is chosen by that root. |
| **Shared module** | Reusable Terraform code fetched from a git repository or registry and called by several roots. |
| **Reconcile** | Compare those roots' migrated module copies and work out which values belong in the shared module and which must stay specific to a deployment. |
| **Proposed module** | The combined module written by `share-modules`. It is a reviewable draft, not a published release. |

### Why migrating one root is not enough

Each root is migrated separately, using its own configuration and state. That produces a
migrated copy of every module it calls. Copies derived from the same original module can
still differ: someone may have added a label in the UI on one deployment, or deployments
may need different values for a new HPE attribute.

If you publish just one root's copy, its deployment-specific values may become settings
for every caller. `tfmigrator share-modules` compares the copies, proposes a common module
and reports differences for review. **It never commits, tags or publishes a module. Those
steps remain yours.**

## How It Works

The workflow is:

**Migrate every root → compare their module copies → review and apply any patches →
publish the module → import and verify in every root.**

1. **Migrate each root.** Run `terraform init` first. Terraform records the downloaded
   module files in `.terraform/modules/modules.json`; `tfmigrator` uses that manifest to
   find them. There is no need to copy fetched modules into the root by hand.
2. **Run `share-modules` with every caller.** It reads their migrated copies and any
   existing shared proposal. It groups modules by source, so roots can use different
   names for calls to the same module.
3. **Review the proposal and report.** The tool writes proposed modules to
   `--shared-modules-dir` and reports and per-root patches to `--report-dir`. If you supply
   `--module-ref`, it also updates the source references in the roots' `migrated/final/`
   files. **It prepares patches for new module arguments; you apply those patches.**
4. **Publish, then import.** Publish the reviewed module version before running Terraform
   against roots that reference it. Each root must then show an import-only plan, followed
   by a plan with `No changes`.

### How differing values are handled

| What the comparison finds | What the tool proposes | What you must check |
| --- | --- | --- |
| All inputs contain the same value or expression | Keep it in the proposed module. | Review the result, including any warnings about lost variable references. Agreement alone does not prove the original intent was preserved. |
| A value differs, the original module never set it, and the HPE attribute is **optional and computed** | Leave the attribute out. Terraform can read the existing value instead of the module choosing one for all deployments. | Confirm each root's plan preserves the live value. If omission proposes a change, make it a per-root input instead. |
| A value differs, the original module never set it, and it is required or not computed | Replace the value with a module variable with no default; prepare patches that pass each root's value. This is called **promoting** the value. | Review the new module interface and apply the root patches. |
| The original module set the attribute, or the difference cannot be classified safely | Report it as unresolved; the proposal retains the first input's value for that attribute. | Resolve it by hand before publishing. Do not treat the retained value as an accepted choice. |

If the provider schema is missing or does not describe an attribute, the tool cannot
judge omission safe. For differing values absent from the original module, it proposes a
variable rather than leaving the attribute out.

## Worked Example: Two Roots, One Module

Suppose `root-a` and `root-b` both call a git module that manages a group and a policy.
Both use `v1.0.0`. After deployment, someone adds the label `edge` to `root-b`'s group in
the UI. The module never managed labels.

The goal is one migrated module version, `v2.0.0`, with both groups unchanged: `root-b`
keeps its label and `root-a` does not acquire it.

Use this directory layout for the commands below:

```text
migration-work/
  root-a/                     # existing configuration and its own state
  root-b/                     # existing configuration and its own state
  morpheus-target-module/     # clean checkout of the module's source repository
  shared/                     # proposals written by share-modules
  share-report/               # reports and any root patches written by share-modules
```

In `root-b`, the existing module call might include:

```hcl
module "target" {
  source = "git::https://example.com/org/morpheus-target-module.git?ref=v1.0.0"

  group_name     = "team-b"
  group_code     = "team-b"
  group_location = "root-b"
  # Other inputs, including credentials and policy settings, are omitted here.
}
```

`example.com` is a placeholder; keep your actual module source URL. The fragments in this
guide illustrate the migration, not a complete deployable module.

Before starting, back up both configurations and their states, pause concurrent changes,
and confirm the correct workspace/backend in each root. Follow the main guide's
[preparation steps](./tfmigrator_migration.md#required-inputs). All callers of a shared
module should start from the same pinned source version; resolve version differences
before comparing their migrations. Keep the original configurations and their fetched
module files available through reconciliation, not just the migrated output.

### 1. Migrate each root

From `migration-work/`, migrate `root-a`:

```bash
(
  set -e
  cd root-a
  terraform init
  terraform show -json > state.json
  tfmigrator migrate \
    --state state.json \
    --working-dir .
)
```

Repeat for `root-b`, using its own state and automatically loaded variable files:

```bash
(
  set -e
  cd root-b
  terraform init
  terraform show -json > state.json
  tfmigrator migrate \
    --state state.json \
    --working-dir .
)
```

The parentheses keep each directory change inside a subshell, so you remain in
`migration-work/` afterwards. `set -e` stops that sequence if a command fails. Resolve any
failure before moving to the next step.

These commands assume the roots use Terraform's automatic variable-file loading.
`migrate` discovers `terraform.tfvars`, then `terraform.tfvars.json`, then
`*.auto.tfvars` and `*.auto.tfvars.json` in lexical filename order. It uses that order
when assembling generation inputs and copies the files into each root's final directory.
Later files can override earlier ones. The current generation step has
[limits on JSON inputs and ten or more staged files](./tfmigrator_migration.md#variable-file-limits-during-generation);
these examples assume HCL variable files within those limits.

**Do not add `--var-file terraform.tfvars` just to include the standard file.** Explicit
var-file arguments take precedence over automatically loaded files. Adding that flag
would make `terraform.tfvars` override values from `*.auto.tfvars`, which is the reverse
of their normal order.

If a deployment originally used explicit override files, keep those overrides and their
order. For example, run this **instead of** the migration command above inside that
original root, if these are its actual override files:

```bash
tfmigrator migrate \
  --state state.json \
  --working-dir . \
  --var-file env/dev.tfvars \
  --var-file overrides.tfvars
```

Keep the same intended variable inputs, including any environment or command-line
values, when planning and verifying the migrated root in Step 5. If the original
deployment deliberately passed a standard file explicitly, preserve that deliberate
override; do not introduce it where the deployment relied on automatic loading.

Each root now has `migrated/final/` and a migrated module copy, in this example
`migrated/modules/target/`. Review migration warnings before continuing. Do not publish
either root's module copy on its own.

### 2. Compare all the roots together

Still in `migration-work/`:

```bash
tfmigrator share-modules \
  --root root-a \
  --root root-b \
  --shared-modules-dir shared \
  --report-dir share-report \
  --module-ref morpheus-target-module=v2.0.0
```

Here, `morpheus-target-module` is the source-derived module name; `v2.0.0` is the version
you intend to publish. The unambiguous call name `target` also works for selecting this
module. The command updates the relevant module source references in the
roots' `migrated/final/` files to that ref. The tag does not exist yet, so wait until
publication before initialising those final configurations. Check the output for skipped
callers and version mismatches: refs can be updated before those problems are reported,
so an updated ref is not proof of a complete proposal.

For this source URL, the output is organised as follows:

```text
shared/morpheus-target-module/                  # proposed module files
share-report/morpheus-target-module/README.md   # comparison and review instructions
share-report/morpheus-target-module/*.patch     # root argument patches, if needed
```

The directory name comes from the **module source**, not the call name `target`. Use the
paths printed by the command if your source is different.

The report lists callers and differing attributes. For the label example, an abridged
attribute entry looks like this:

```text
hpe_morpheus_group.this.labels  (main.tf)
  root-a:        (not set)
  root-b:        ["edge"]
  -> left out of the proposed module
```

The report also explains why the attribute can be omitted: the original module never set
it, and the HPE schema marks it optional and computed. That should preserve each group's
existing value. The later plans are the check that it really does.

### 3. Review the report and apply any root patches

Read the report and inspect the proposed `.tf` files:

```bash
cat share-report/morpheus-target-module/README.md
```

Check for unresolved differences, lost expressions or variables, and any manual steps the
report lists. Read `TODO(tfmigrator)` comments in the proposal too: an original input may
have become a deployment-specific literal even when all migrated copies agree. Restore
the intended expression before publishing. The report helps with this review; it does
not enumerate or prove every unchanged attribute.

For labels that are simply left out, there may be no root patch. When the
tool promotes values to module inputs, it writes patches to add the arguments to the
callers. It does **not** apply them automatically.

For example, **if the report lists `root-a.patch`**, check and apply it from
`migration-work/`, directing the patch to that root's final directory:

```bash
git apply --check --directory=root-a/migrated/final \
  share-report/morpheus-target-module/root-a.patch
git apply --directory=root-a/migrated/final \
  share-report/morpheus-target-module/root-a.patch
```

These paths assume `migration-work/` is outside a Git working tree or is its top-level
directory. If it is nested inside another checkout, run from that checkout's top level
and adjust both paths to include the prefix. Git's handling of subdirectories can
otherwise skip patch paths.

Do the same for every root patch listed, substituting its root and filename. Review the
resulting changes. Do not apply a patch twice; if it no longer applies cleanly, inspect
the files rather than forcing it. Calls using `count` or `for_each`, missing calls, and
values referring to module-local expressions may need manual argument edits; follow the
report's notes rather than assuming a patch handles every instance.

### 4. Publish the reviewed module

Copy the proposed module files into the module repository checkout. Compare the proposed
file set with the existing one and remove any obsolete Terraform files **after review**;
a simple copy will not remove them. The proposal contains top-level `.tf` files, not a
complete repository. Preserve required templates, scripts and other module assets, as
well as README and licence files.

From `migration-work/`, this example starts a dedicated branch at the original `v1.0.0`
tag in a clean checkout. This avoids accidentally overwriting later module work. If you
must use a newer release base, integrate the proposal with its changes deliberately.

```bash
git -C morpheus-target-module switch -c migrate-to-hpe-v2 v1.0.0
cp shared/morpheus-target-module/*.tf morpheus-target-module/
git -C morpheus-target-module status --short
git -C morpheus-target-module diff
git -C morpheus-target-module add -- '*.tf'
git -C morpheus-target-module diff --cached
git -C morpheus-target-module commit -m "Migrate to the HPE provider"
git -C morpheus-target-module push -u origin migrate-to-hpe-v2
```

Follow your repository's review and release process. Once the reviewed commit is ready
to release, create and push a **new** tag from that commit:

```bash
git -C morpheus-target-module tag v2.0.0
git -C morpheus-target-module push origin v2.0.0
```

Use a tag that does not already exist; do not move an existing release tag. If your review
process merges or squashes the change, first check out the resulting release commit.
The migrated callers already reference `?ref=v2.0.0` because of `--module-ref`. Without
that flag, update their references yourself or rerun `share-modules` with the chosen ref.

### 5. Import and verify every root

**Before `terraform init`, configure a separate, initially empty destination state for
each final root.** A new directory does not isolate a remote backend; the migrated files
can retain the original backend configuration. Give each final root its own destination
key or workspace, and do not copy/migrate the original state into it during initialisation.
Keep the originals backed up and pause applies from the old configurations.

Use the same variable-loading behavior for generation, the import plan and the
post-import verification plan. The main examples below rely on automatic loading of
the files copied in Step 1; they do not pass standard files explicitly. If your root
uses explicit overrides, use the [override-file variation](#planning-with-explicit-override-files)
below for both plans instead.

After the module version is available, initialise and plan from `migration-work/` for
`root-a`:

```bash
terraform -chdir=root-a/migrated/final init
terraform -chdir=root-a/migrated/final fmt
terraform -chdir=root-a/migrated/final validate
terraform -chdir=root-a/migrated/final plan -out=migration.tfplan
```

**Stop if the plan contains anything other than the intended imports**: no creates,
updates, replacements or destroys. After review, apply that saved plan and check again:

```bash
terraform -chdir=root-a/migrated/final apply migration.tfplan
terraform -chdir=root-a/migrated/final plan
# Expected: No changes. Your infrastructure matches the configuration.
```

The saved plan already contains the chosen variable values; do not add `-var-file` to
`terraform apply migration.tfplan`.

Now initialise, format, validate and plan **independently for `root-b`**, using its own
variable inputs:

```bash
terraform -chdir=root-b/migrated/final init
terraform -chdir=root-b/migrated/final fmt
terraform -chdir=root-b/migrated/final validate
terraform -chdir=root-b/migrated/final plan -out=migration.tfplan
```

Review `root-b`'s plan too; only proceed if it contains the intended imports and no
infrastructure changes. Then apply and verify:

```bash
terraform -chdir=root-b/migrated/final apply migration.tfplan
terraform -chdir=root-b/migrated/final plan
# Expected: No changes. Your infrastructure matches the configuration.
```

After adopting the objects, stop applying the old configurations so that two states do
not compete to manage them.

In the group example, inspect `root-b`'s imported group too:

```bash
(
  cd root-b/migrated/final
  terraform state show module.target.hpe_morpheus_group.this
)
```

Its `labels` should still contain `edge`, even though the proposed module omits `labels`.
If omission causes Terraform to plan a change, preserve the value with an explicit
per-root module input instead. Import-only and `No changes` plans are acceptance checks,
not results the tool can guarantee in advance.

### Planning with explicit override files

If you used Step 1's explicit override example, the files are copied by basename:
`env/dev.tfvars` becomes `dev.tfvars` in the final directory, and `overrides.tfvars`
keeps its name. Neither filename is automatically loaded by Terraform.

After that root's `init`, `fmt` and `validate`, replace its import-plan command with:

```bash
terraform -chdir=root-a/migrated/final plan \
  -var-file=dev.tfvars \
  -var-file=overrides.tfvars \
  -out=migration.tfplan
```

Review and apply the saved plan as above. Then use the same explicit files, in the same
order, for verification:

```bash
terraform -chdir=root-a/migrated/final plan \
  -var-file=dev.tfvars \
  -var-file=overrides.tfvars
```

Use the corresponding paths for `root-b` if it also uses explicit overrides. With
`-chdir`, the filenames are relative to the final directory. Do not newly add any
automatically loaded file to these flags: that would change its precedence.

## When Values Must Differ Per Root

Leaving an attribute out is not always safe. A required attribute must have a value; an
optional but non-computed attribute may be cleared when omitted.

For a differing value that the original module never set, `share-modules` handles this by
**promoting it to a module input**. For example, deployments may have different workload
types that the HPE instance resource requires:

```text
hpe_morpheus_instance.this.instance_type_id  (main.tf)
  root-a:        10
  root-b:        9
  -> promoted to var.instance_type_id (no default); each root passes its own value
```

The numeric IDs are illustrative, not fixed IDs for particular workload types. In this
hpegl case, the old configuration uses `instance_type_code` while the HPE resource needs
`instance_type_id`. Adding the new input does not automatically remove the module's old
inputs; review that interface too.

The exact variable name depends on the resource and any existing variables; use the name
in the generated report. The proposed module declares it without a default and uses it
in the resource. **The per-root patches supply each caller's argument** — apply them as
shown in Step 3 before planning.

Unlike leaving a value unmanaged, promotion makes Terraform manage it through the module
from now on. Review that decision as well as the values. It changes the module interface,
which is why a new major version such as `v2.0.0` is appropriate.

## Several Modules, Several Roots

You can compare all the shared modules used by several roots in one run. Each module is
compared across the roots that actually call it. Repeat `--module-ref` for each module:

```bash
tfmigrator share-modules \
  --root root-a --root root-b \
  --shared-modules-dir shared \
  --module-ref team=v2.0.0 \
  --module-ref quota=v2.0.0
```

Each module has its own proposal and report subdirectory. Review them all, apply any root
patches, and publish each module before planning in its callers.

If the same call name refers to different modules in different roots, it is ambiguous.
Use the source-derived module name shown in the warning with `--module-ref`, rather than
the ambiguous call name.

### Nested modules

**Modules called inside other modules are not supported end to end yet.** The workflow
above is for modules called directly from a root. If a shared module itself calls a
local or fetched child module, `migrate` may fail to find or convert that child's
resource definitions and stop with resources left unmigrated.

Migrate such module hierarchies by hand for now. Do not apply or publish incomplete
output. `share-modules` can detect nested calls and print publishing-order notes, but
that does not mean `migrate` can produce usable nested-module output; the notes are not
a workaround for this limitation.

### Registry module versions

Fetched registry modules can be discovered and compared too, but the automated ref
handling described above is for git sources with `?ref=`. `--module-ref` does not update a
registry call's `version` argument, and the git-ref mismatch check does not compare
registry versions. Verify the callers use the same original registry version yourself,
publish through your registry's release process, then update each migrated caller's
`version` explicitly.

## Command Reference

| Flag | Meaning |
| --- | --- |
| `--root`, `-r` | Original root directory whose migration has already completed. Required and repeatable: name every caller, not just its `migrated/final/` directory. |
| `--shared-modules-dir` | Directory where proposed shared modules are written. Required. Use a review directory, not the live module repository. |
| `--output-dir`, `-d` | Each root's migration output directory, relative to that root. Default: `migrated`. |
| `--report-dir` | Parent directory for per-module reports and root patches. Default: `share-report` beside `--shared-modules-dir`. |
| `--module-ref` | Intended published ref, as `name=ref`; repeatable. Updates callers' refs, not the remote repository. |
| `--provider-schema` | HPE schema from `terraform providers schema -json`. By default the tool looks for `generated/provider-schema.json` in the roots' migration outputs and uses the first available file. |

### Optional: start the proposal during `migrate`

You can add the shared-module flags to a root's migration:

```bash
# Run inside one original root, after terraform init and the state export.
tfmigrator migrate \
  --state state.json \
  --working-dir . \
  --shared-modules-dir ../shared \
  --module-ref target=v2.0.0
```

This compares that root's migrated modules with any existing shared proposal. It is a
convenience, **not a replacement for the final all-roots comparison**. Once every root is
migrated, run `share-modules` with all callers as in Step 2. A proposal that has seen only
one root cannot reveal differences in another.

## Safety Properties

- **Publishing is your decision.** The tool writes proposals, reports, patches and requested
  caller-ref updates. It does not commit, tag or push the module repository.
- **The proposal is not an automatic approval.** Read every reported difference and manual
  action. Unresolved values can remain in the draft; do not publish them by accident.
- **Include every root before publishing.** An existing shared copy is also compared.
  A root added later can require a different proposal and another release tag.
- **Keep reviewed work safe.** Rerunning the command rewrites proposed `.tf` files and
  generated reports/patches. Preserve reviewed changes before rerunning it.
- **Verify in every root.** Only apply import-only plans, then confirm `No changes` and
  deployment-specific values. Stop if the plans disagree with the intended migration.

## Troubleshooting

| Symptom | What to do |
| --- | --- |
| `has no migrated copy ... run migrate (or merge) for it first` | Finish that root's migration. `share-modules` reads migration output, not just the original configuration. Do not publish a proposal missing a caller. |
| `Module resource definition ... not found in provided files` or `N resources were not migrated`, in a module that calls other modules | Check the [nested-module limitation](#nested-modules). Migrate that hierarchy manually; do not continue to reconcile, publish or apply the incomplete output. |
| No fetched modules are found | Check that `--root` names the original roots and that `terraform init` created their module manifests. |
| Callers use different source versions | Align them on the intended original version, re-migrate, then compare again. The tool reports the mismatch instead of reconciling those versions as one migration. |
| A git source has no `?ref=` | Pin the source before migrating. A moving branch does not identify an immutable original version. |
| The report cannot find/read a provider schema | Supply the generated schema with `--provider-schema`, or regenerate it. Without schema evidence, differing values absent from the original module are promoted rather than omitted. |
| A value is marked `not resolved`, or a lost-input warning appears | Review the original expression and restore the intended variable/expression or resolve the difference by hand. |
| `terraform init` cannot find the new ref | Check that the reviewed tag/version has been published and the migrated caller references it. |

For other generation, merge or validation problems, see
[tfmigrator Troubleshooting](./tfmigrator_troubleshooting.md).
