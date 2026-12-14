---
page_title: "tfmigrator"
subcategory: "Migration"
---

## What This Guide Covers

Use `tfmigrator` to move an existing Terraform configuration from the
[Morpheus](./morpheus_to_hpe_migration.md) or [hpegl](./hpegl_to_hpe_migration.md) provider
to the HPE provider. The tool detects which provider you use, translates the provider and
resource blocks, and writes a new configuration for you to review. It also writes import
blocks so that Terraform can adopt the existing infrastructure rather than recreate it.

The aim is to change **how Terraform manages your resources**, not the resources themselves.
`tfmigrator` writes its output to a separate directory and preserves your variables,
expressions, modules and configuration structure where possible. You review that output
and the Terraform plan before applying anything.

Choose one of two workflows:

| Workflow | When to use it |
| --- | --- |
| [Full pipeline (`migrate`)](#full-pipeline-migrate) | Recommended for most migrations. One command runs all the configuration-conversion steps. You then review, import and verify. |
| [Individual steps](#individual-steps) | Use this when you want to inspect or adjust the output between conversion steps. |

Both workflows use the same conversion steps. You do **not** need to run the individual
steps after a successful `migrate`.

Other useful sections:

- [Required inputs](#required-inputs) — prepare the configuration and state export.
- [Appliance lookups](#appliance-lookups) — resolve identifiers missing from the source state.
- [Module handling](#module-handling) — local and fetched modules.
- [Migrating Shared Modules](./tfmigrator_module_migration.md) — a separate guide for modules
  used by several configurations.

**Terminology:** a *root configuration* is the directory where you run Terraform for a
deployment. A *module* is a reusable configuration called by that root. *State* is
Terraform's record of which existing objects belong to the configuration. In this guide,
*workspace directory* means the root's working directory, not a named Terraform workspace.

---

## Installation

Download `tfmigrator` from the [HPE provider releases page](https://github.com/HPE/terraform-provider-hpe/releases).
Choose the archive for your operating system and processor. You can use a browser, the
install scripts below, or the manual commands in this section.

For a machine without Internet access, download the archive on a connected machine and
transfer it before following the extraction and installation steps. In the manual
examples, replace `x.y.z` with the release number you want.

### Install Scripts

The [Linux](https://github.com/HPE/terraform-provider-hpe/blob/-/scripts/install-tfmigrator.sh),
[Windows](https://github.com/HPE/terraform-provider-hpe/blob/-/scripts/install-tfmigrator-windows.ps1)
and [macOS](https://github.com/HPE/terraform-provider-hpe/blob/-/scripts/install-tfmigrator-macos.sh)
install scripts download the latest release and install it in the appropriate location
for your operating system.

~> The install scripts support release v2.0.0 and later. Prior to v2.0.0 the release archives were published under the name `migration_tool` rather than `tfmigrator`; to install an earlier version, download the `migration_tool_*` archive manually from the [releases page](https://github.com/HPE/terraform-provider-hpe/releases).

### Linux

The following examples use Bash on Linux (x64).

1. On a Linux operating system with Internet access, download tfmigrator from GitHub using the shell.

   ```console
   RELEASE=x.y.z
   wget -q https://github.com/HPE/terraform-provider-hpe/releases/download/v${RELEASE}/tfmigrator_${RELEASE}_linux_amd64.zip
   ```

2. Extract the archive.

   ```console
   unzip tfmigrator_${RELEASE}_linux_amd64.zip
   ```

3. Move the binary to a directory in your PATH.

   ```console
   sudo mv tfmigrator_v${RELEASE} /usr/local/bin/tfmigrator
   sudo chmod +x /usr/local/bin/tfmigrator
   ```

4. Verify the installation.

   ```console
   tfmigrator --version
   ```

### macOS

The following example uses Zsh (default) on macOS (Apple Silicon).

1. On a macOS operating system with Internet access, install wget with [Homebrew](https://brew.sh).

   ```console
   brew install wget
   ```

2. Download tfmigrator from GitHub using the shell.

   ```console
   RELEASE=x.y.z
   wget -q https://github.com/HPE/terraform-provider-hpe/releases/download/v${RELEASE}/tfmigrator_${RELEASE}_darwin_arm64.zip
   ```

3. Extract the archive.

   ```console
   unzip tfmigrator_${RELEASE}_darwin_arm64.zip
   ```

4. Move the binary to a directory in your PATH.

   ```console
   sudo mv tfmigrator_v${RELEASE} /usr/local/bin/tfmigrator
   sudo chmod +x /usr/local/bin/tfmigrator
   ```

5. Verify the installation.

   ```console
   tfmigrator --version
   ```

### Windows

The following examples use PowerShell on Windows (x64).

1. On a Windows operating system with Internet access, download tfmigrator using PowerShell.

   ```powershell
   Set-Variable -Name "RELEASE" -Value "x.y.z"
   Invoke-WebRequest https://github.com/HPE/terraform-provider-hpe/releases/download/v${RELEASE}/tfmigrator_${RELEASE}_windows_amd64.zip -outfile tfmigrator_${RELEASE}_windows_amd64.zip
   ```

2. Extract the archive.

   ```powershell
   Expand-Archive tfmigrator_${RELEASE}_windows_amd64.zip
   cd tfmigrator_${RELEASE}_windows_amd64
   ```

3. Move the binary to a directory in your PATH.

   The example below writes to `System32` and requires an elevated PowerShell session.
   You can instead use another directory on your PATH that you have permission to write to.

   ```powershell
   Move-Item tfmigrator_v${RELEASE}.exe C:\Windows\System32\tfmigrator.exe
   ```

4. Verify the installation.

   ```powershell
   tfmigrator --version
   ```

---

## Version check

At startup, `tfmigrator` checks the [releases page](https://github.com/HPE/terraform-provider-hpe/releases)
for a newer version. If one is available, it prints a notice to standard error at the end
of the command. The check runs alongside the command and does not change its result.

The check makes one HTTPS request with a short timeout and honours `HTTPS_PROXY` and
`HTTP_PROXY`. It does not run for `--version`, `--help` or the `help` command. To disable
it, set `HPE_IGNORE_VERSION_CHECK`, the same environment variable used by the HPE provider:

```bash
export HPE_IGNORE_VERSION_CHECK=1
```

---

## What tfmigrator Preserves

The merge step combines information from state with the intent expressed in your original
configuration. It preserves:

- Variable references (`var.*`), expressions and interpolation.
- Core block structure where possible, including modules.
- Configuration comments, except inline comments on resources whose schemas change.

Review the result, especially where the HPE resource has a different schema. Preservation
is not a substitute for checking the generated configuration and each root's plan.

---

## Command Summary

| Command | What it does |
| --- | --- |
| `migrate` | Runs the full configuration-conversion pipeline, including provider cleanup. |
| `migrate-providers` | Translates Morpheus or hpegl provider blocks into `hpe` provider blocks. |
| `generate` | Uses the source state to produce resource configuration and import blocks (`generated.tf` and `import.tf`). |
| `merge` | Combines generated resources with the original configuration, preserving its expressions and structure where possible. |
| `migrate-datasources` | Rewrites `hpegl_vmaas_*` and `morpheus_*` data sources to their HPE equivalents and updates references. |
| `cleanup-providers` | Removes replaced source/intermediary provider blocks, the broker data source and unused `required_providers` entries. Runs automatically in `migrate`. |
| `share-modules` | Compares the migrated copies of shared modules across roots and prepares a proposal for you to publish. See [Migrating Shared Modules](./tfmigrator_module_migration.md). |
| `clean` | Applies cleanup rules to generated configuration. Runs automatically in `generate` unless you use `--no-cleanup`; it can also process externally generated files. |

After either the full pipeline or the individual steps, run Terraform in the migrated
output to initialise, validate, review the plan and import. The
[apply workflow](#apply-workflow) also explains when a refresh-only apply is useful.

---

## Required Inputs

Before starting:

1. Keep a backup of the original configuration and state, and pause concurrent changes to
   the deployment. The generated output is a new configuration, not permission to apply
   both the old and new configurations to the same objects.
2. Initialise the original root with `terraform init`. This installs its providers and
   fetches its modules. Select the correct state/backend and Terraform workspace for the
   deployment you intend to migrate.
3. Export that deployment's state in **show-JSON format** from the original root:

   ```bash
   terraform show -json > state.json
   ```

   Use `terraform show -json`, not `terraform state pull`; the formats differ.
4. Keep the original `.tf` files, including the source provider configuration, available.
   You also need the credentials and variable values required to read the deployment.

!> State exports, variable files and generated credential files may contain secrets.
Protect them like the original state, and do not commit them to source control.

-> `migrate` and `migrate-providers` create the `hpe` provider block from your existing
configuration. You only need to supply your own HPE provider context if you run `generate`
without first running `migrate-providers`; see [Step 2](#step-2-generate-migration-artifacts).

---

## Full Pipeline (`migrate`)

`migrate` is the recommended starting point. It detects the source provider and runs
`migrate-providers` → `generate` → `merge` → `migrate-datasources` for you. It creates the
configuration and import blocks; **you still review and apply the Terraform plan**.

It also performs the work of
[`cleanup-providers`](#step-5-remove-superseded-provider-configuration-cleanup-providers),
split into two parts:

1. Before `migrate-datasources`: it removes the superseded source and intermediary provider blocks
   and the broker data source.
2. After `migrate-datasources`: it prunes the now-unused `required_providers` entries.

Doing the cleanup in this order avoids temporary warnings about the removed broker data
source. The manual workflow runs that same cleanup once at the end instead (see
[Step 5](#step-5-remove-superseded-provider-configuration-cleanup-providers)). It also needs
you to integrate the generated HPE provider context into the merged files; `migrate` does
that for you.

### Basic command

Run this from the original root, after exporting `state.json`:

```bash
tfmigrator migrate \
  --state state.json \
  --working-dir . \
  --original .
```

`migrate` discovers the root's standard variable files in Terraform's normal order:
`terraform.tfvars`, `terraform.tfvars.json`, then `*.auto.tfvars` and
`*.auto.tfvars.json` in lexical filename order. It carries those files into the final
configuration. Do not add an explicit `--var-file terraform.tfvars` unless the deployment
already uses that explicit override: it would give the standard file precedence over
auto-loaded overrides. Use `--var-file` for intentional explicit overrides and retain
their order in subsequent Terraform plans; see the
[shared-module override example](./tfmigrator_module_migration.md#planning-with-explicit-override-files).

### Variable-file limits during generation

The discovery order above follows Terraform, but the current isolated generation step
has two limitations: it stages file contents under numbered `.auto.tfvars` names without
preserving a `.json` suffix or zero-padding the numbers. JSON variable files can therefore
fail to parse, and ten or more staged files can load out of order (`10` before `2`).

For now, use HCL `.tfvars` inputs and keep the total number staged for generation below
ten, including any generated credential file. If necessary, prepare a migration copy
with converted or consolidated inputs and verify its effective values match the original
deployment before proceeding. These limits apply to both `migrate` and standalone
`generate`; normal Terraform plans in the final directory retain Terraform's own loading
rules. The examples in these guides assume inputs within these generation limits.

### Migrate flags

- `--state, -s` Path to Terraform state JSON from `terraform show -json > state.json` (required)
- `--working-dir, -w` Workspace directory containing the original Terraform configuration (default `.`)
- `--output-dir, -o` Root output directory (default `./migrated`)
- `--terraform-path` Path to the `terraform` binary (default `terraform`)
- `--var-file` Explicit override file(s) passed after discovered automatic variable files during generation, repeatable (default: no explicit overrides)
- `--var` Individual variable value(s) passed to Terraform plan in `key=value` format, repeatable (default none)
- `--original` Original Terraform file(s)/directory(ies) to include in the final merge, repeatable (defaults to `--working-dir`)
- `--import-id-var` Value(s) for composite import-id tokens the source state cannot resolve, `token=value`, repeatable (see [Appliance Lookups](#appliance-lookups))
- `--no-appliance-lookups` Disable appliance lookups; values the source cannot supply fall back to `--import-id-var` and `terraform.tfvars` TODO entries
- `--shared-modules-dir` Also reconcile this root's shared modules into this directory (see [Migrating Shared Modules](./tfmigrator_module_migration.md))
- `--module-ref` Ref the module callers should point at once a migrated module is published, `name=ref`, repeatable
- `--dry-run` Show what would be done without writing files (default `false`)

### Migrate output

With the default `--output-dir`, the main output directories are:

| Directory | Contents |
| --- | --- |
| `migrated/provider-config/` | The generated `hpe` provider blocks, with credential declarations and `credentials.auto.tfvars` when needed and values are available. |
| `migrated/generated/` | Intermediate resource configuration and import blocks, including `generated.tf` and `import.tf`. |
| `migrated/final/` | The configuration to review and run: merged resources, rewritten data sources and cleaned-up provider configuration. |

Roots with fetched modules also have migrated module copies under `migrated/modules/`.
For shared modules, complete the [shared-module workflow](./tfmigrator_module_migration.md)
before importing in the roots.

The `migrate` command derives the provider context and credentials from your existing configuration
automatically, so you do not need to hand-author a `--provider-config` file as you would when running
`generate` on its own.

### Next steps after `migrate`

Review the files in `migrated/final/`, including any warnings or TODO values, before running
Terraform there. For this import-based workflow, configure a **separate, initially empty
destination state** before `terraform init`. A new directory does not isolate a remote
backend: check any retained backend configuration and use a distinct destination key or
workspace. Do not copy or migrate the original state into it during initialisation.
Keep the original state backed up and pause applies from the old configuration.

Then initialise and plan:

```bash
cd migrated/final
terraform init
terraform fmt
terraform validate
terraform plan -out=migration.tfplan
```

**Stop unless the plan contains only the intended imports:** no creates, updates,
replacements or destroys. After reviewing it:

```bash
terraform apply migration.tfplan
terraform plan
# Expected: No changes. Your infrastructure matches the configuration.
```

A refresh-only apply is an optional, separate step for updating Terraform's record of
objects it already manages; it does not replace the import apply. See
[Apply Workflow](#apply-workflow) for details.

---

## Appliance Lookups

Some HPE resources need identifiers that the old provider did not store in state. For
example, several network resources need the ID of the appliance's NSX-T network
integration. If that ID is missing from the source state, `tfmigrator` can read it from the
appliance instead of asking you to find it yourself.

Lookups run automatically where the migration configuration defines one. `generate` uses
them to fill missing parts of import IDs; the full `migrate` workflow also uses them to fill
variables in the final `terraform.tfvars`. The bundled hpegl lookup finds the NSX network
integration and supplies the `network_server_id` and `network_integration_id` values where
they are needed.

### Safeguards

1. **Lookup requests are read-only.** They use HTTP GET and do not create, update or delete
   infrastructure. Authentication may first require a token exchange; that is separate
   from the resource lookup.
2. **You are told before a request is sent.** The output identifies the endpoint, why it
   is needed and the sources of the credentials. It does not print the token itself.
3. **An answer must be unambiguous.** If the connection cannot be resolved, the request
   fails, or there is no single usable match, the tool reports the problem rather than
   choosing an answer. You must supply the missing value explicitly before completing the
   migration; a missing import-ID value can stop generation.

Your explicit values for unresolved import-ID parts (`--import-id-var`) take precedence
over lookup results. They do not replace parts already resolved from the source state.
The tool also preserves values you have supplied in the final `terraform.tfvars` rather
than replacing them with lookup results.

### What a lookup looks like

For example, a lookup announcement can look like this (the URL and ID are illustrative):

```text
Appliance lookup "nsx_integration_id": GET https://<appliance>/api/networks/servers — resolving the id of the appliance's NSX network integration
  needed by: hpe_morpheus_network_dhcp_server.demo import id
  Credentials: url from var file terraform.tfvars; access_token from the TF_VAR_morpheus_token environment variable (read-only request; the token is never logged).
  ✓ resolved: 1
```

### Connection and credentials

The tool reads the HPE provider configuration and attempts to resolve its connection
details. It supports:

- **Access token:** use the appliance URL and existing token.
- **Username and password:** obtain a token through the appliance login exchange.
- **HPE GreenLake PCE:** use `pce_identity` or `pce_disconnected_identity` to resolve the
  appliance connection through the broker exchange, obtaining an IAM token first if needed.

These follow the provider's authentication flows, but the lookup resolver is not a full
Terraform evaluator. It resolves literal scalar values and simple `var.name` references;
it does not evaluate arbitrary locals, data-source references, object traversals or
variable defaults. If it cannot resolve the configured credentials, it disables lookups
and explains why. Use explicit values in that case.

For referenced variables, explicit command-line values take precedence over supplied
variable files (later files win), which take precedence over `TF_VAR_*` environment
variables. `migrate` also discovers the root's standard Terraform variable files;
standalone `generate` needs its files passed with `--provider-var-file`.

### Where the value lands

For an import ID made of several parts (a *composite import ID*), the lookup fills the
missing part. For a migrated attribute supplied through a TODO-marked root variable, a
non-dry-run `migrate` writes the resolved value into `migrated/final/terraform.tfvars`,
after the data-source and provider-cleanup steps. Standalone `generate` does not write
these final variable assignments.

A comment records the value's source — its *provenance* — so a later reader can tell why it
is there. For example:

```hcl
network_server_id = 1 # resolved by the "nsx_integration_id" appliance lookup — the id of the appliance's NSX network integration
```

An existing entry or commented mention of the variable in the final file prevents the
tool from appending another assignment. Review commented TODO entries yourself; their
presence does not mean the value has been supplied. Preserving an entry also does not
prevent the lookup request from being made.

### Opting out

Use `--no-appliance-lookups` with `migrate` or `generate` to disable these lookups. You then
supply unresolved import-ID parts with `--import-id-var` and fill any TODO entries in the
final `terraform.tfvars` yourself. In `token=value`, *token* means the name of an import-ID
part, such as `network_server_id`; it does not mean an authentication token.

For example, if you have verified that your integration ID is `1`:

```bash
tfmigrator migrate \
  --state state.json \
  --working-dir . \
  --no-appliance-lookups \
  --import-id-var network_server_id=1
```

`--import-id-var` supplies the import-ID part. Still review the final variable file for
any attribute values that need your input. Disabling lookups does not make migration an
offline operation: Terraform still needs to read resources during generation.

---

## Individual Steps

This is the alternative to `migrate`, not a continuation of it. Use it to review the
translated provider blocks or the generated resource configuration before the next step.

The individual flow is: **Step 1** `migrate-providers` → **Step 2** `generate` → **Step 3** `merge`
→ **Step 4** `migrate-datasources` → **Step 5** `cleanup-providers`.

Unless a command explicitly changes directory, run these examples from the original root.
The manual examples use `provider-config/` and `generated/` beside the source files, then
write the final result to `migrated/`. This differs from the full pipeline's
`migrated/provider-config/`, `migrated/generated/` and `migrated/final/` layout.

---

## Step 1: Transform Provider Blocks (`migrate-providers`)

`migrate-providers` reads the original provider configuration and writes the equivalent
`hpe` provider blocks. When needed, it also writes credential `variable` declarations
and, where credential values are available, a `credentials.auto.tfvars` file.

For hpegl, this includes translating the GreenLake IAM configuration into an HPE provider
`morpheus { pce_identity { ... } }` block. See the
[hpegl migration guide](./hpegl_to_hpe_migration.md) for the details of that transformation.

### Basic command

```bash
tfmigrator migrate-providers \
  --working-dir . \
  --output-dir ./provider-config
```

### Migrate-providers flags

- `--working-dir, -w` Workspace directory to scan for provider configurations (default `.`)
- `--output-dir, -o` Output directory for generated provider files (default `./provider-config`)
- `--config, -c` Migration config: `auto` to detect from the workspace, an embedded config name (`hpegl`, `morpheus`), or a filesystem path (default `auto`)
- `--dry-run` Show what would be generated without writing files (default `false`)

Pass the generated `./provider-config` directory to `generate` via `--provider-config`.
If `credentials.auto.tfvars` was produced, supply it via `--provider-var-file` too.

---

## Step 2: Generate Migration Artifacts

### Basic command

```bash
tfmigrator generate \
  --state state.json \
  --provider-config ./provider-config \
  --provider-var-file terraform.tfvars
```

This example assumes `terraform.tfvars` is the root's only variable file. Unlike
`migrate`, standalone `generate` needs you to list all applicable files explicitly.
Preserve the root's load order: `terraform.tfvars`, `terraform.tfvars.json`, then its
`*.auto.tfvars` / `*.auto.tfvars.json` in lexical order, followed by any intentional
explicit override files. Omit files that do not exist.

The [generation variable-file limits](#variable-file-limits-during-generation) also apply
to standalone `generate`; discovery of a JSON file does not mean the isolated generation
step can consume its contents unchanged.

This uses the provider context produced in Step 1. If Step 1 created
`provider-config/credentials.auto.tfvars`, pass it first with
`--provider-var-file ./provider-config/credentials.auto.tfvars`, before the root's files.
If referenced variable
declarations live in your original `variables.tf`, add `--provider-config ./variables.tf`
(or the appropriate declaration file). Standalone `generate` does not automatically
include those declarations.

If you are running `generate` without
Step 1, use a hand-authored provider context such as `--provider-config ./provider.tf`;
the [provider context example](#provider-context-standalone-generate-only) below shows what
it must contain.

### Generate flags

- `--state, -s` Path to Terraform state JSON from `terraform show -json > state.json` (required)
- `--output-dir, -o` Output directory for generated files (default `./generated`)
- `--terraform-path` Path to the `terraform` binary (default `terraform`)
- `--provider-config` Provider context files or directories containing `terraform` and provider blocks (and any required `variable` / `locals` blocks); repeatable
- `--provider-var-file` Optional var-file(s) for provider context, repeatable (default none)
- `--provider-var` Optional variable(s) passed to Terraform plan in `key=value` format, repeatable (default none)
- `--original` Original Terraform files or directories used to recover write-only values and their import digests; repeatable (defaults to the working directory)
- `--import-id-var` Explicit values for missing composite import-ID parts, `token=value`; repeatable
- `--no-appliance-lookups` Disable appliance lookups for missing import-ID values
- `--no-cleanup` Skip automatic cleanup pass (default `false`)
- `--dry-run` Preview output without writing files (default `false`)

### Generate output

| File | Contents |
| --- | --- |
| `generated/generated.tf` | Resources whose schemas stay the same. |
| `generated/generated_morpheus.tf` or `generated/generated_hpegl.tf` | Resources whose schemas change, grouped by source provider. Only applicable files are produced. |
| `generated/import.tf` | Import blocks for the migrated resources. |

`generate` runs cleanup automatically unless you pass `--no-cleanup`.

### Provider context (standalone `generate` only)

`generate` runs Terraform internally to read existing resources and produce configuration.
Its *provider context* is the set of provider declarations, required-provider entries and
variables Terraform needs for that work. Supply it with `--provider-config`.

- If you ran Step 1 first, point `--provider-config` at its generated `provider-config/`
  directory and include any additional declaration files it references. You do not need
  to write a new provider block yourself. The full `migrate` command arranges its own
  provider context under `migrated/provider-config/` automatically.
- If you are running `generate` **on its own**, supply a context that configures the `hpe`
  provider and any other providers the context references. This can be an existing file
  such as `./provider.tf` or `./main.tf`, or temporary files created for this step. You do
  not need a source-provider block solely to generate HPE resources.

For example, this context uses variables and declares both the original Morpheus provider
and HPE provider. The source-provider declaration is only needed if your context uses it:

```hcl
terraform {
  required_providers {
    morpheus = {
      source  = "gomorpheus/morpheus"
      version = "0.14.1"
    }
    hpe = {
      source  = "HPE/hpe"
      version = ">= 2.0.0"
    }
  }
}


provider "morpheus" {
  url      = var.morpheus_url
  username = var.morpheus_username
  password = var.morpheus_password
}

provider "hpe" {
  morpheus {
    url      = var.morpheus_url
    username = var.morpheus_username
    password = var.morpheus_password
  }
}

variable "morpheus_url" {
  type = string
}

variable "morpheus_username" {
  type = string
}

variable "morpheus_password" {
  type      = string
  sensitive = true
}
```

Include declarations for every variable referenced by the provider context. For a
single-file context, put those `variable` blocks in that file, as above; then pass their
values with `--provider-var-file` or `--provider-var`.

For a temporary context you can instead use literal values in place of `var.*` references,
such as `url = "YOURURLHERE"`, `username = "YOURUSERNAMEHERE"` and
`password = "YOURPASSWORDHERE"` in `.provider/provider.tf`. That removes the need for
variable declarations, but leaves secrets in a file. Protect it and remove it when no
longer needed. Prefer a protected variable file over putting secrets in shell commands.

---

## Optional Step 2.5: Run `clean` Manually

Use this when:

- You ran `generate --no-cleanup`
- You want to inspect cleanup changes separately
- You are cleaning a generated file from another workflow

Recommended in-place cleanup:

```bash
# Morpheus source
tfmigrator clean \
  --input ./generated/generated_morpheus.tf \
  --config morpheus \
  --in-place

# hpegl source
tfmigrator clean \
  --input ./generated/generated_hpegl.tf \
  --config hpegl \
  --in-place
```

If you prefer a separate output file:

```bash
# Morpheus source
tfmigrator clean \
  --input ./generated/generated_morpheus.tf \
  --config morpheus \
  --output ./generated/cleaned.tf
```

The `--config` flag is required and takes an embedded config name (`morpheus` or `hpegl`) or a filesystem path to a cleanup config directory - use the value matching your source provider.

If you write to `cleaned.tf`, use it in place of the file you cleaned when specifying
`--generated` in Step 3. Explicit `--generated` flags disable auto-discovery, so list the
other applicable generated files too; do not accidentally omit resources from another
file. Keep only one version of each resource in those inputs.

---

## Step 3: Merge Into Original Config

### Recommended command

`--original` searches directories recursively for `.tf` files. From the original root:

```bash
tfmigrator merge \
  --original . \
  --var-file terraform.tfvars
```

This manual example assumes `terraform.tfvars` is the only variable file to carry over.
Standalone `merge` copies only the files named with `--var-file`; repeat that flag for
any other standard/auto-loaded files and intentional override files the root uses.
Here the flag controls **copying**, not Terraform's variable precedence. Keep automatic
filenames unchanged so Terraform loads them normally in the destination; only repeat
the original explicit overrides as `-var-file` arguments when planning there.

### Merge flags

- `--generated, -g` Path(s) to generated Terraform file(s), repeatable. If omitted, auto-discovers `generated.tf` and `generated_*.tf` from `./generated`
- `--original, -o` Original Terraform configuration file(s) and/or directories, repeatable (required)
- `--output-dir, -d` Output directory for merged configuration (default `./migrated`)
- `--imports-file` Explicit imports file path (auto-discovered from generated file location when omitted)
- `--var-file` Var-file(s) to copy into output directory, repeatable (default none)
- `--modules-output-dir` Directory for migrated fetched-module files (by default, a `modules/` directory beside the merged output: `./modules` when `--output-dir` is `./migrated`)
- `--dry-run` Preview changes only (default `false`)
- `--no-color` Disable ANSI color in diff display (default `false`)
- `--verbose, -v` More detailed logs (default `false`)

### What merge does

- Where a resource keeps the same schema, `merge` renames it and keeps existing
  expressions and variable references where possible.
- Where its schema changes, `merge` combines the generated attributes with the original
  configuration.
- It writes the result to `--output-dir` for review, rather than overwriting the source.

If the output still contains resources using the source provider, `merge` reports them
under **Unmigrated resources** and exits with an error. The files remain available for
inspection; do not apply or publish that mixed output until those resources are resolved.

### Integrate the HPE provider context (manual workflow only)

Standalone `merge` does not automatically install Step 1's provider context in the merged
output. Before using that output:

1. Place the generated `hpe` provider blocks in the corresponding migrated root/module.
2. Add the HPE `required_providers` entry to its existing requirements, avoiding duplicate
   requirements blocks.
3. Include the required credential variable declarations and values, without duplicating
   declarations already present. Keep credential files protected.

There is no `merge --provider-config` option. The full `migrate` pipeline performs this
integration automatically; this is one reason to prefer it over the manual workflow.

If you plan to use `share-modules` after standalone `merge`, use the layout it expects:
`--output-dir ./migrated/final --modules-output-dir ./migrated/modules`, with generation
output under `migrated/generated/`. Pass each applicable generated file to `merge` using
repeatable `--generated` flags: its default discovery still searches `./generated`, not
`./migrated/generated`. Then use `./migrated/final` for Step 4's `--input`, Step 5's
`--target-dir`, provider-context integration and subsequent Terraform commands.
The [shared-module worked example](./tfmigrator_module_migration.md#worked-example-two-roots-one-module)
uses `migrate` to arrange these directories automatically, which is the recommended
workflow when `share-modules` will follow.

---

## Step 4: Rewrite Data Sources (`migrate-datasources`)

`migrate-datasources` rewrites `hpegl_vmaas_*` and `morpheus_*` data source blocks to their
`hpe_morpheus_*` equivalents, updates references to them, and removes data sources that have no HPE
equivalent (for example `hpegl_vmaas_morpheus_details`).

### Basic command

```bash
tfmigrator migrate-datasources \
  --input ./migrated \
  --in-place
```

### Migrate-datasources flags

- `--input, -i` Input directory/files to process, repeatable (default `.`)
- `--output-dir, -o` Output directory for rewritten files (default `./migrated`)
- `--config, -c` Config source: `auto` (all embedded sets), a single embedded name (`hpegl`, `morpheus`), or a filesystem path (default `auto`)
- `--in-place` Modify files in place instead of writing to `--output-dir` (default `false`)
- `--dry-run` Preview changes without writing (default `false`)
- `--no-color` Disable ANSI color in the dry-run diff (default `false`)
- `--verbose, -v` Show detailed transformation info (default `false`)

Point `--input` at your merged output (for example `./migrated` from Step 3) and use `--in-place` to
rewrite the data source blocks there. The one-shot `migrate` command runs this step automatically
against `migrated/final/`.

---

## Step 5: Remove Superseded Provider Configuration (`cleanup-providers`)

The HPE provider block replaces the old provider configuration. Until that old
configuration is removed, Terraform may still try to install and authenticate providers
you no longer need.

Run `cleanup-providers` last in the manual workflow. It removes the replaced source and
intermediary provider blocks, the broker data source that connected them (for example
`hpegl_vmaas_morpheus_details`), and unused `required_providers` entries.

The command needs **two directories**:

- `--working-dir`: the original configuration, used to identify the provider chain.
- `--target-dir`: the migrated output, where it removes the obsolete configuration.

Do not use the migrated output as the original: Step 4 may already have removed the broker
data source needed to identify that chain.

-> The manual sequence can report references to the removed broker data source, followed
by a cleanup note that an intermediary provider still refers to it. For that replaced
provider chain, these are temporary warnings: cleanup uses the untouched original to
identify and remove it. For that chain, the final cleaned provider configuration is
identical to the result of `migrate`; only the cleanup order differs, avoiding those
warnings in the full pipeline. This comparison is about provider cleanup, not the whole
manual workflow. Other unresolved data-source references still need review.

### Basic command

```bash
tfmigrator cleanup-providers \
  --working-dir . \
  --target-dir ./migrated
```

### Cleanup-providers flags

- `--working-dir, -w` Original configuration to detect against (default `.`)
- `--target-dir, -t` Migrated output to clean up (default `./migrated/final`)
- `--config, -c` Migration config: `auto` to detect from the workspace, or an embedded config name (`hpegl`, `morpheus`) (default `auto`)
- `--dry-run` Show what would be removed without writing files (default `false`)

The default `--target-dir` (`./migrated/final`) matches the layout the full `migrate` command produces.
For the individual flow, point `--target-dir` at the output directory `merge` wrote to in Step 3
(`./migrated` by default), as shown above.

---

## Dry-Run Workflow (Recommended)

Before writing the final output, preview generation and merging separately. A dry-run of
`generate` does not create the files that `merge` needs, so run generation for real between
the two previews. Repeat your Step 2 command with `--dry-run`, retaining all provider
context and variable flags you used. For the basic generated-context example:

-> A dry-run is not an offline mode. Generation can still create temporary files, run
Terraform initialisation/planning and make read requests, including appliance lookups.

```bash
tfmigrator generate \
  --state state.json \
  --provider-config ./provider-config \
  --provider-var-file terraform.tfvars \
  --dry-run

# After an actual generation
tfmigrator merge \
  --original . \
  --var-file terraform.tfvars \
  --dry-run
```

Include any additional credential files or declaration files from Step 2 in the preview
as well. Keep the merge preview's variable-file flags the same as the real merge so that
it previews those copies too.

What to review in merge dry-run output:

1. `Merge Results` counts
2. `Merge Transformations` lines
3. Unified diff section (`Proposed Changes`)


---

## Dry-Run Output Example

Example excerpt from a successful `merge --dry-run` run:

```text
Merging configurations...

=== Merge Results ===

Resources added: 0
Resources merged: 2
Modules updated: 0

Dry run completed - no files were modified

=== Merge Transformations ===
~ Updated same-schema module resource morpheus_python_script_task.task -> hpe_morpheus_task_python_script (preserved original attributes)
~ Updated module resource morpheus_max_cores_policy.user_policy -> hpe_morpheus_policy (affects all instances)

=== Proposed Changes (Unified Diff) ===
--- user-policy/main.tf
+++ user-policy/main.tf
@@
- resource "morpheus_max_cores_policy" "user_policy" {
+ resource "hpe_morpheus_policy" "user_policy" {
    description = "Max cores policy for user ${var.user_name}"
    enabled     = var.enabled
-   user_id     = var.user_id
+   associated_resource_id   = var.user_id
+   associated_resource_type = "User"
  }
```

- In terminal output, removed lines are red and added lines are green.

---

## Apply Workflow

**Prerequisite for the manual example:** complete
[Step 1 (`migrate-providers`)](#step-1-transform-provider-blocks-migrate-providers) and
[Step 2 (`generate`)](#step-2-generate-migration-artifacts) without `--dry-run` first.
They must have produced `./provider-config/` and `./generated/` in the original root.
The `merge` command below discovers `generated.tf` and the applicable `generated_*.tf`
files there automatically; omitting `--generated` does not generate those files.

After the merge preview looks correct, run it without `--dry-run`, integrate the HPE
provider context, complete the data-source and provider-cleanup steps, then review
Terraform's plan.

Choose the output layout before running these commands:

| Workflow | Directory where you run the final Terraform commands |
| --- | --- |
| Manual Steps 1–5, with no subsequent `share-modules` | `./migrated`, as in the example below. Generation output is in `./generated`. |
| Full `migrate`, including roots that will use `share-modules` | `./migrated/final`; generated files and fetched-module copies are in `./migrated/generated` and `./migrated/modules`. Follow the [shared-module guide](./tfmigrator_module_migration.md) before importing shared-module roots. |

If you deliberately use standalone commands before `share-modules`, configure them to
use the second layout as described in
[Step 3](#integrate-the-hpe-provider-context-manual-workflow-only); do not use the first
layout's commands unchanged. If you already used `migrate`, skip the manual conversion
commands entirely and follow [Next steps after migrate](#next-steps-after-migrate).

Before initialising either output, arrange the separate, initially empty destination state
described in [Next steps after migrate](#next-steps-after-migrate). Check retained backend
blocks rather than assuming the output directory has a different state.

```bash
# Run from the original root, after Steps 1–2 have written provider-config/ and generated/.
# This example uses the manual layout without a later share-modules step.
tfmigrator merge \
  --original . \
  --var-file terraform.tfvars \
  --output-dir ./migrated
```

**Pause here:** integrate the generated HPE provider context into `./migrated` as described
in [Step 3](#integrate-the-hpe-provider-context-manual-workflow-only). Once that manual
step is complete, continue from the original root:

```bash
tfmigrator migrate-datasources --input ./migrated --in-place
tfmigrator cleanup-providers --working-dir . --target-dir ./migrated

cd ./migrated
terraform init
terraform fmt
terraform validate
terraform plan -out=migration.tfplan
```

Review the saved plan. Only continue if it contains imports with no infrastructure changes:

```bash
terraform apply migration.tfplan
terraform plan
```

The final plan should report **No changes**. If the import plan proposes infrastructure
changes, stop and resolve them rather than accepting them as part of the migration.

**Optional refresh-only step:** `terraform apply --refresh-only` updates the state for
objects Terraform already manages, without changing the objects. It does not perform the
import-only apply above. If you need it, review its proposed state changes, run it, then
create and review a fresh normal plan before applying. Do not apply a previously saved
plan after changing state.

---

## Module Handling

`generate` adds the original module address as a comment on resources it extracts from a
module. For example:
```hcl
# Original module address: module.user_policy["bob.user"].morpheus_max_cores_policy.user_policy
resource "hpe_morpheus_policy" "user_policy_module_user_policy__bob_user" {
  associated_resource_id   = 5
  associated_resource_type = "User"
  config_max_cores = {
    max_cores = "35"
  }
  description = "Max cores policy for user bob.user"
  enabled     = true
  name        = "max_cores_policy_bob.user"
  policy_type = {
    code = "maxCores"
  }
}
```

During `merge`, that address tells the tool which module owns the resource. It can then
update the module rather than leave a flattened resource in the root. A preview might
show:

```diff
=== Proposed Changes (Unified Diff) ===
--- user-policy/main.tf
+++ user-policy/main.tf
@@ -1,13 +1,19 @@
-  resource "morpheus_max_cores_policy" "user_policy" {
+  resource "hpe_morpheus_policy" "user_policy" {
     name = "max_cores_policy_${var.user_name}"
+    policy_type = {
+      code = "maxCores"
+    }
+    associated_resource_id   = var.user_id
+    associated_resource_type = "User"
+    config_max_cores = {
       max_cores = var.max_cores
+    }
     description = "Max cores policy for user ${var.user_name}"
     enabled     = var.enabled
-    scope       = "user"
-    user_id     = var.user_id
   }
   
-  resource "morpheus_python_script_task" "task" {
+  
+  resource "hpe_morpheus_task_python_script" "task" {
     name                = var.task_name
     code                = var.task_code
     labels              = var.labels
```

**Local modules:** include their configuration in `merge --original`. In the example,
that means `./user-policy`. Because `--original` searches recursively, `--original .`
usually suffices when the module directories are beneath the original root.

**Remote modules (git or registry):** run `terraform init` in the original root before
migrating. `tfmigrator` reads `.terraform/modules/modules.json` to find the fetched files;
you do not need to copy those modules into the root or change their source to a local path.

**Modules shared by several roots:** migrate each root, then compare and reconcile their
module copies with `share-modules` before publishing a shared version. Follow
[Migrating Shared Modules](./tfmigrator_module_migration.md) for the complete workflow.

**Modules called inside other modules:** not supported end to end yet. The workflow
above covers modules called directly from a root. If a module itself calls a local or
fetched child module, `migrate` may report `Module resource definition ... not found in
provided files` and fail with `N resources were not migrated`. Migrate that hierarchy
by hand for now; do not apply or publish incomplete output. See the
[nested-module limitation](./tfmigrator_module_migration.md#nested-modules).

---

## Common Patterns

### Using provider var files during generate

```bash
tfmigrator generate \
  --state state.json \
  --provider-config ./provider.tf \
  --provider-var-file terraform.tfvars \
  --provider-var-file secrets.auto.tfvars \
  --output-dir ./generated
```

Declare the variables referenced by this single-file provider context in `provider.tf`.
The `.tfvars` files supply values, not declarations.

### Copying var files into migrated output during merge

```bash
tfmigrator merge \
  --original . \
  --var-file terraform.tfvars \
  --var-file env/dev.tfvars \
  --output-dir ./migrated
```

Files are copied by basename, so `env/dev.tfvars` becomes `migrated/dev.tfvars`. Unlike
`terraform.tfvars` or `*.auto.tfvars`, this filename is not loaded automatically by
Terraform. In the migrated directory, use
`terraform plan -var-file=dev.tfvars -out=migration.tfplan` and pass the same variable
inputs to the post-import verification plan.

### Explicit imports file (if auto-discovery is not desired)

```bash
tfmigrator merge \
  --original . \
  --imports-file ./generated/import.tf \
  --output-dir ./migrated
```

---

## Troubleshooting

For common `generate`, `merge`, and resource-specific migration issues, see [tfmigrator Troubleshooting](./tfmigrator_troubleshooting.md).
