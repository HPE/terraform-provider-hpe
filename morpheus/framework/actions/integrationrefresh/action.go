// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

// Package integrationrefresh is the hpe_morpheus_integration_refresh action:
// it asks Morpheus to refresh (sync) an integration now — a Git repository's
// new commits, an Ansible or Chef server's inventory, a CMDB's records —
// instead of waiting for the periodic sync, and by default waits for the
// sync to finish.
package integrationrefresh

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/configure"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/actions/refresh"
)

var (
	_ action.Action                   = &Action{}
	_ action.ActionWithConfigure      = &Action{}
	_ action.ActionWithValidateConfig = &Action{}
)

// PollInterval is how often the action looks at the integration while
// waiting. A variable so tests can shorten it.
var PollInterval = 2 * time.Second

func NewAction() action.Action {
	return &Action{}
}

type Action struct {
	configure.ActionWithMorpheusConfigure
}

// Model is the action's configuration.
type Model struct {
	IntegrationId types.Int64  `tfsdk:"integration_id"`
	Wait          types.Bool   `tfsdk:"wait"`
	Timeout       types.String `tfsdk:"timeout"`
}

func (a *Action) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_integration_refresh"
}

func (a *Action) Schema(_ context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Refreshes (syncs) an integration now — a Git repository's new commits, an automation server's " +
			"inventory — instead of waiting for the periodic sync; by default the action waits for the sync to " +
			"finish. Invoke it on demand with `terraform apply -invoke=action.hpe_morpheus_integration_refresh.<name>`, " +
			"or trigger it from a resource's `lifecycle.action_trigger`. Requires Terraform 1.14 or later.",
		MarkdownDescription: "Refreshes (syncs) an integration now — a Git repository's new commits, an automation server's " +
			"inventory — instead of waiting for the periodic sync; by default the action waits for the sync to " +
			"finish. Invoke it on demand with `terraform apply -invoke=action.hpe_morpheus_integration_refresh.<name>`, " +
			"or trigger it from a resource's `lifecycle.action_trigger`. Requires Terraform 1.14 or later.",
		Attributes: map[string]schema.Attribute{
			"integration_id": schema.Int64Attribute{
				Required:            true,
				Description:         "The ID of the integration to refresh.",
				MarkdownDescription: "The ID of the integration to refresh.",
				Validators:          []validator.Int64{int64validator.AtLeast(1)},
			},
			"wait":    refresh.WaitAttribute("the integration"),
			"timeout": refresh.TimeoutAttribute(),
		},
	}
}

func (a *Action) ValidateConfig(ctx context.Context, req action.ValidateConfigRequest, resp *action.ValidateConfigResponse) {
	var m Model
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, _, diags := refresh.Settings(m.Wait, m.Timeout)
	resp.Diagnostics.Append(diags...)
}

func (a *Action) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	var m Model
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}

	wait, timeout, diags := refresh.Settings(m.Wait, m.Timeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := m.IntegrationId.ValueInt64()
	what := fmt.Sprintf("integration %d", id)

	client, err := a.NewClient(ctx)
	if err != nil {
		resp.Diagnostics.AddError("refresh integration", what+": failed to create client: "+err.Error())

		return
	}

	progress := func(msg string) {
		if resp.SendProgress != nil {
			resp.SendProgress(action.InvokeProgressEvent{Message: msg})
		}
	}

	// The probe before the refresh, so the wait can tell the sync it starts
	// from an earlier one; it also names the integration and finds a missing
	// one before anything is asked of it.
	before, err := probe(ctx, client, id)
	if err != nil {
		resp.Diagnostics.AddError("refresh integration", what+": "+err.Error())

		return
	}

	what = fmt.Sprintf("integration %d (%s)", id, before.Name)

	// Through the raw transport, as the probe is: the response carries the
	// integration, which the generated client types as a many-way oneOf.
	if err := refresh.PostJSON(ctx, client, fmt.Sprintf("/api/integrations/%d/refresh", id), nil); err != nil {
		resp.Diagnostics.AddError("refresh integration", what+": refresh request failed: "+err.Error())

		return
	}

	if !wait {
		progress(fmt.Sprintf("%s: refresh queued", what))

		return
	}

	progress(fmt.Sprintf("%s: refresh queued, waiting for the sync", what))

	if _, err := refresh.Wait(ctx, what, before, timeout, PollInterval, func(ctx context.Context) (refresh.Probe, error) {
		return probe(ctx, client, id)
	}, progress); err != nil {
		resp.Diagnostics.AddError("refresh integration", err.Error())
	}
}

// integrationStatus is the part of GET /api/integrations/{id} the wait
// reads. The response is one of many type-specific shapes in the API
// description; these fields are common to all of them.
type integrationStatus struct {
	Integration struct {
		Name          string     `json:"name"`
		Status        string     `json:"status"`
		StatusMessage *string    `json:"statusMessage"`
		StatusDate    *time.Time `json:"statusDate"`
		LastSync      *time.Time `json:"lastSync"`
	} `json:"integration"`
}

// probe reads the integration's sync state.
func probe(ctx context.Context, client *sdk.APIClient, id int64) (refresh.Probe, error) {
	var p refresh.Probe
	var got integrationStatus

	if err := refresh.GetJSON(ctx, client, fmt.Sprintf("/api/integrations/%d", id), &got); err != nil {
		return p, err
	}

	i := got.Integration
	p.Name = i.Name
	p.Status = i.Status
	if i.StatusMessage != nil {
		p.StatusMessage = *i.StatusMessage
	}
	if i.StatusDate != nil {
		p.StatusDate = *i.StatusDate
	}
	if i.LastSync != nil {
		p.LastSync = *i.LastSync
	}

	return p, nil
}
