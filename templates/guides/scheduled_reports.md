---
page_title: "Scheduled reports by email"
subcategory: "Guides"
---

## What This Guide Covers

How to have Morpheus produce a report — here, a tenant's users and instances —
and email it on a schedule, entirely from Terraform. Morpheus has no "report
schedule" object; the pattern is an **operational workflow** of two tasks (a
script that writes the report, an email task that sends it) run by a **job** on
an **execute schedule**. The script's output reaches the email through the
workflow's task results.

The configuration below was run end to end on Morpheus 9.1.2 with provider
v2.2.0 and the v2.3.0 candidate: the script ran on the appliance and read its
token from Cypher, the email task received the whole output in
`results.tenantReport`, the job fired on its execute schedule as well as by
hand, and the mail arrived at the recipient with the report as its body.

## How the pieces fit

```
hpe_morpheus_execute_schedule   when it runs (cron)
        │
hpe_morpheus_job_workflow       runs the workflow on that schedule, in the appliance context
        │
hpe_morpheus_workflow_operational   the tasks, in order
        ├── hpe_morpheus_task_shell_script   writes the report; result_type = "value"
        └── hpe_morpheus_task_email          body = <%=results.<script task code>%>
```

Two Morpheus rules make this work:

- A script task with a **`result_type`** stores its entire output on the
  `results` variable under the task's **`code`** (`results.myCode`), and every
  later task in the same workflow phase can read it. `value` keeps the output
  as one string; `json` and `keyValue` parse it so fields are addressable as
  `results.myCode.field`.
- Task fields that take Morpheus variables — the email task's `content` and
  `subject` among them — are rendered when the task runs, so
  `<%=results.myCode%>` in the email body becomes the report.

Only tasks in the **same phase** see each other's results; an operational
workflow has one phase, so ordering the two tasks is enough.

A job (`hpe_morpheus_job_task`) that runs a single task cannot do this: it has
no second task to receive the result. The workflow is what sequences the
script and the email and carries the report between them.

## The configuration

```terraform
variable "morpheus_url" { type = string }
variable "tenant_id" { type = number }
variable "report_recipient" { type = string }
variable "reporting_api_token" {
  type      = string
  sensitive = true
}

# The API token the report script reads from Cypher at run time, so it is never
# written into the task itself. A token from the morph-api client lasts a year.
resource "hpe_morpheus_cypher_secret" "reporting_token" {
  key   = "reporting/api-token"
  value = var.reporting_api_token
  ttl   = 0
}

# 1. Produce the report. The whole output becomes results.tenantReport.
resource "hpe_morpheus_task_shell_script" "report" {
  name           = "Tenant report"
  code           = "tenantReport"
  source_type    = "local"
  execute_target = "local" # run on the appliance, which can reach its own API
  result_type    = "value" # save stdout as a string
  script_content = templatefile("${path.module}/tenant-report.sh.tftpl", {
    tenant_id = var.tenant_id
    api_url   = var.morpheus_url
  })
}

# 2. Email the report. The body is the first task's output, which is HTML, sent
#    as the whole message rather than inside the appliance's branded template.
resource "hpe_morpheus_task_email" "email" {
  name                        = "Email tenant report"
  code                        = "emailTenantReport"
  email_address               = var.report_recipient
  subject                     = "Tenant report"
  source                      = "local"
  content                     = "<%=results.tenantReport%>"
  skip_wrapped_email_template = true
}

# 3. The two tasks, in order; results are shared within this phase.
resource "hpe_morpheus_workflow_operational" "report" {
  name     = "Generate and email tenant report"
  platform = "all"
  task_ids = [
    hpe_morpheus_task_shell_script.report.id,
    hpe_morpheus_task_email.email.id,
  ]
}

# 4. When: 07:00 on the first day of every month, in the time zone of choice.
resource "hpe_morpheus_execute_schedule" "monthly" {
  name      = "Monthly at 07:00"
  enabled   = true
  time_zone = "Europe/Stockholm"
  schedule  = "0 7 1 * *"
}

# 5. Run the workflow on the schedule. The appliance context needs no server or instance.
resource "hpe_morpheus_job_workflow" "report" {
  name                  = "Monthly tenant report"
  enabled               = true
  workflow_id           = hpe_morpheus_workflow_operational.report.id
  schedule_mode         = "scheduled"
  execution_schedule_id = hpe_morpheus_execute_schedule.monthly.id
  context_type          = "appliance"
}
```

The script template, `tenant-report.sh.tftpl`, beside the configuration.
Terraform fills in `${api_url}` and `${tenant_id}`; the `<%= %>` Cypher read
passes through `templatefile` untouched and is resolved by Morpheus when the
task runs. The report is emitted as HTML tables with inline styles, sized to
the reader's window, so that it renders the same in every mail client.

```bash
#!/bin/bash
# Tenant report. Runs on the appliance (execute_target = "local"); everything
# written to stdout becomes results.tenantReport, the email's body.
set -euo pipefail

TOKEN='<%=cypher.read("secret/reporting/api-token")%>'
API='${api_url}'
TENANT='${tenant_id}'

# -f makes curl fail on an HTTP error (an expired token, a 500) instead of
# handing back the error body as if it were data. -k skips TLS verification,
# for an appliance with a self-signed certificate: drop it when the appliance's
# certificate is trusted.
get() {
  curl -fsSk --max-time 60 -H "Authorization: Bearer $TOKEN" -H 'Accept: application/json' "$API$1"
}

# The API is tenant-aware: tenantId scopes the instance listing to the tenant,
# and the account endpoints are the tenant's own. Each call is assigned on its
# own line and exported afterwards: `export X="$(cmd)"` would hide a failure of
# cmd from `set -e`.
TENANT_JSON="$(get "/api/accounts/$TENANT")"
USERS_JSON="$(get "/api/accounts/$TENANT/users?max=200")"
INSTANCES_JSON="$(get "/api/instances?tenantId=$TENANT&max=200&sort=name")"
export API TENANT TENANT_JSON USERS_JSON INSTANCES_JSON

python3 - <<'PY'
import json, os, sys, datetime
from html import escape as e

def section(variable, key):
    """The named part of an API response; the task fails if it is not there."""
    data = json.loads(os.environ[variable])
    if key not in data:
        sys.exit(f"{variable}: the API response has no '{key}': {str(data)[:200]}")
    return data[key]

tenant = section("TENANT_JSON", "account") or {}
users = section("USERS_JSON", "users") or []
instances = section("INSTANCES_JSON", "instances") or []
now = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%d %H:%M UTC")

FONT = "font-family:Arial,Helvetica,sans-serif;font-size:13px"
TH = f'style="{FONT};text-align:left;padding:5px 8px;border:1px solid #999999"'
TD = f'style="{FONT};padding:5px 8px;border:1px solid #999999"'
NUM = TD.replace("padding", "text-align:right;padding")

def table(headers, rows, numeric=()):
    out = ['<table width="100%" cellspacing="0" cellpadding="0" style="border-collapse:collapse;margin:0 0 18px">']
    out.append("<tr>" + "".join(f"<th {TH}>{e(h)}</th>" for h in headers) + "</tr>")
    for row in rows:
        out.append("<tr>" + "".join(
            f"<td {NUM if i in numeric else TD}>{e(str(c))}</td>" for i, c in enumerate(row)) + "</tr>")
    out.append("</table>")
    return "\n".join(out)

def gb(b):
    return f"{(b or 0) / 1024 ** 3:.1f}"

print('<div style="max-width:960px">')
print(f'<h2 style="{FONT};font-size:18px;margin:0 0 6px">Tenant report: {e(tenant.get("name") or "")} '
      f'<span style="font-weight:normal">(tenant id {tenant.get("id")})</span></h2>')
print(f'<p style="{FONT};margin:0 0 16px">Generated {e(now)} &middot; '
      f'Appliance {e(os.environ["API"])} &middot; Active: {"yes" if tenant.get("active") else "no"} &middot; '
      f'Subdomain: {e(tenant.get("subdomain") or "-")} &middot; '
      f'Role: {e((tenant.get("role") or {}).get("authority") or "-")}</p>')

print(f'<h3 style="{FONT};font-size:15px;margin:0 0 6px">Users ({len(users)})</h3>')
print(table(["Username", "Email", "Display name"],
            [(u.get("username") or "", u.get("email") or "", u.get("displayName") or "") for u in users]))

print(f'<h3 style="{FONT};font-size:15px;margin:0 0 6px">Instances ({len(instances)})</h3>')
rows, cores, mem, disk = [], 0, 0, 0
for i in instances:
    c, m, d = i.get("maxCores") or 0, i.get("maxMemory") or 0, i.get("maxStorage") or 0
    cores, mem, disk = cores + c, mem + m, disk + d
    rows.append((i.get("name") or "", i.get("status") or "",
                 (i.get("instanceType") or {}).get("code") or "",
                 (i.get("cloud") or {}).get("name") or "",
                 c, gb(m), gb(d), (i.get("dateCreated") or "")[:10]))
rows.append(("Total", "", "", "", cores, gb(mem), gb(disk), ""))
print(table(["Name", "Status", "Type", "Cloud", "Cores", "Memory (GB)", "Disk (GB)", "Created"],
            rows, numeric=(4, 5, 6)))
print("</div>")
PY
```

## Notes

- **Tenant-specific data.** The script decides what the report contains, and
  the Morpheus API is tenant-aware: `tenantId` on the instance listing (and on
  the invoices and budgets endpoints) scopes it to one tenant, and the
  `/api/accounts/<id>` endpoints are that tenant's own. A token of a user
  *within* the tenant sees only that tenant's data and is the alternative to the
  filter. Several tenants are several jobs, or one script that loops. A cost
  report is the same pattern against `/api/invoices?tenantId=<id>`.
- **Credentials.** Keep the API token out of the task: the script reads it from
  Cypher with `<%=cypher.read("secret/<key>")%>`, which the appliance resolves
  when the task runs. `hpe_morpheus_cypher_secret` manages the secret, and
  changing `var.reporting_api_token` writes the new token to Cypher. The
  appliance URL and tenant id are ordinary Terraform variables interpolated
  into the script. Note that `value` also stores the token in the Terraform
  state, so the state must be protected like any other secret. To keep it out
  of state, set `value_wo` instead of `value` (Terraform 1.11 or later): the
  token is sent to Morpheus and never written to state.
- **Formatting.** A plain-text report lined up for a fixed-width font comes out
  ragged, because mail clients render it in a proportional font even inside
  `<pre>`; and the appliance's branded email template (logo, *Sign In*,
  footer) is a fixed-width column that a wide table overflows. Hence the HTML
  tables at `width="100%"` with inline styles only, and
  `skip_wrapped_email_template = true` so the report is the whole message.
- **The email needs SMTP.** The email task uses the appliance's SMTP settings
  (`hpe_morpheus_setting_appliance`, the `smtp_*` attributes); without them the
  task fails and the job shows the error.
- **Structured results.** With `result_type = "json"` the script's output is
  parsed and fields are addressable in the email as
  `<%=results.tenantReport.total%>`, which suits a templated email better than
  building the HTML in the script.
- **Running it now.** A job with `schedule_mode = "scheduled"` runs on the
  schedule only; to test, execute the job from the appliance (its *Execute*
  action, or `PUT /api/jobs/<id>/execute`) and read the output of each task in
  the job's execution history. The scheduler itself can be exercised by
  pointing `schedule` at a minute a few minutes ahead and restoring it after.
- **Failure behaviour.** A failed API call fails the task, and the workflow
  stops before the email — no report is better than a wrong one. Three things
  in the script make that true, and a script adapted from it needs all three:
  `set -e`; `curl -f`, without which an HTTP error such as an expired token
  returns an error body and exit status 0; and assigning each result before
  exporting it, because `export X="$(cmd)"` discards the status of `cmd`. The
  Python then refuses a response that lacks the part it expects, so an error
  answered with HTTP 200 does not become a report of zero users. The job's
  execution history shows which task failed and why.
