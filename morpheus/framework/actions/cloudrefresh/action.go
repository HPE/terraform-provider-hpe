// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

// Package cloudrefresh is the hpe_morpheus_cloud_refresh action: it asks
// Morpheus to refresh (sync) a cloud now, as the Refresh button on the cloud
// does, instead of waiting for the periodic sync, and by default waits for
// the sync to finish.
package cloudrefresh

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/configure"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/actions/refresh"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/errfmt"
)

var (
	_ action.Action                   = &Action{}
	_ action.ActionWithConfigure      = &Action{}
	_ action.ActionWithValidateConfig = &Action{}
)

// PollInterval is how often the action looks at the cloud while waiting.
// A variable so tests can shorten it.
var PollInterval = 5 * time.Second

// periodPattern is a billing period, YYYYMM.
var periodPattern = regexp.MustCompile(`^[0-9]{6}$`)

func NewAction() action.Action {
	return &Action{}
}

type Action struct {
	configure.ActionWithMorpheusConfigure
}

// Model is the action's configuration.
type Model struct {
	CloudId types.Int64  `tfsdk:"cloud_id"`
	Mode    types.String `tfsdk:"mode"`
	Period  types.String `tfsdk:"period"`
	Rebuild types.Bool   `tfsdk:"rebuild"`
	Wait    types.Bool   `tfsdk:"wait"`
	Timeout types.String `tfsdk:"timeout"`
}

func (a *Action) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_refresh"
}

func (a *Action) Schema(_ context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Refreshes (syncs) a cloud now, as the cloud's Refresh button does, instead of waiting for " +
			"the periodic sync; by default the action waits for the sync to finish. Invoke it on demand with " +
			"`terraform apply -invoke=action.hpe_morpheus_cloud_refresh.<name>`, or trigger it from a resource's " +
			"`lifecycle.action_trigger`. Requires Terraform 1.14 or later.",
		MarkdownDescription: "Refreshes (syncs) a cloud now, as the cloud's Refresh button does, instead of waiting for " +
			"the periodic sync; by default the action waits for the sync to finish. Invoke it on demand with " +
			"`terraform apply -invoke=action.hpe_morpheus_cloud_refresh.<name>`, or trigger it from a resource's " +
			"`lifecycle.action_trigger`. Requires Terraform 1.14 or later.",
		Attributes: map[string]schema.Attribute{
			"cloud_id": schema.Int64Attribute{
				Required:            true,
				Description:         "The ID of the cloud to refresh. A disabled cloud cannot be refreshed.",
				MarkdownDescription: "The ID of the cloud to refresh. A disabled cloud cannot be refreshed.",
				Validators:          []validator.Int64{int64validator.AtLeast(1)},
			},
			"mode": schema.StringAttribute{
				Optional: true,
				Description: "The refresh to run instead of the standard one: \"daily\" (the daily inventory job) or " +
					"\"costing\" (the invoice job). These run in the background without reporting on the cloud, so " +
					"the action does not wait for them.",
				MarkdownDescription: "The refresh to run instead of the standard one: `daily` (the daily inventory job) or " +
					"`costing` (the invoice job). These run in the background without reporting on the cloud, so " +
					"the action does not wait for them.",
				Validators: []validator.String{stringvalidator.OneOf("daily", "costing")},
			},
			"period": schema.StringAttribute{
				Optional: true,
				Description: "For mode \"costing\": the billing period to refresh as YYYYMM, for example \"202611\"; " +
					"defaults to the current month.",
				MarkdownDescription: "For mode `costing`: the billing period to refresh as `YYYYMM`, for example `\"202611\"`; " +
					"defaults to the current month.",
				Validators: []validator.String{stringvalidator.RegexMatches(periodPattern, "must be a month as YYYYMM")},
			},
			"rebuild": schema.BoolAttribute{
				Optional:            true,
				Description:         "For mode \"costing\": purge the period's existing invoices before refreshing.",
				MarkdownDescription: "For mode `costing`: purge the period's existing invoices before refreshing.",
			},
			"wait":    refresh.WaitAttribute("the cloud"),
			"timeout": refresh.TimeoutAttribute(),
		},
	}
}

// ValidateConfig checks the settings that depend on each other: a timeout
// must parse, and period and rebuild belong to the costing mode.
func (a *Action) ValidateConfig(ctx context.Context, req action.ValidateConfigRequest, resp *action.ValidateConfigResponse) {
	var m Model
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, _, diags := refresh.Settings(m.Wait, m.Timeout)
	resp.Diagnostics.Append(diags...)

	if m.Mode.IsUnknown() || m.Mode.ValueString() == "costing" {
		return
	}

	for name, set := range map[string]bool{
		"period":  !m.Period.IsNull(),
		"rebuild": !m.Rebuild.IsNull(),
	} {
		if set {
			resp.Diagnostics.AddAttributeError(path.Root(name), "only for the costing refresh",
				name+" applies to mode = \"costing\" only")
		}
	}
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

	id := m.CloudId.ValueInt64()
	what := fmt.Sprintf("cloud %d", id)

	client, err := a.NewClient(ctx)
	if err != nil {
		resp.Diagnostics.AddError("refresh cloud", what+": failed to create client: "+err.Error())

		return
	}

	progress := func(msg string) {
		if resp.SendProgress != nil {
			resp.SendProgress(action.InvokeProgressEvent{Message: msg})
		}
	}

	// The probe before the refresh, so the wait can tell the sync it starts
	// from an earlier one; it also names the cloud and finds a missing one
	// before anything is asked of it.
	before, err := probe(ctx, client, id)
	if err != nil {
		resp.Diagnostics.AddError("refresh cloud", what+": "+err.Error())

		return
	}

	what = fmt.Sprintf("cloud %d (%s)", id, before.Name)

	body := sdk.RefreshCloudsRequest{}
	mode := m.Mode.ValueString()
	if mode != "" {
		body.Mode = sdk.PtrString(mode)
	}
	if !m.Period.IsNull() {
		body.Period = m.Period.ValueStringPointer()
	}
	if !m.Rebuild.IsNull() {
		body.Rebuild = sdk.PtrString(fmt.Sprintf("%t", m.Rebuild.ValueBool()))
	}

	result, hresp, err := client.CloudsAPI.RefreshClouds(ctx, id).RefreshCloudsRequest(body).Execute()
	refused := result != nil && result.Success != nil && !*result.Success
	if err != nil || hresp == nil || hresp.StatusCode != http.StatusOK || result == nil || refused {
		resp.Diagnostics.AddError("refresh cloud", what+": refresh request failed: "+errfmt.ErrMsg(err, hresp))

		return
	}

	switch {
	case mode != "":
		progress(fmt.Sprintf("%s: %s refresh queued", what, mode))

		return
	case !wait:
		progress(fmt.Sprintf("%s: refresh queued", what))

		return
	}

	progress(fmt.Sprintf("%s: refresh queued, waiting for the sync", what))

	if _, err := refresh.Wait(ctx, what, before, timeout, PollInterval, func(ctx context.Context) (refresh.Probe, error) {
		return probe(ctx, client, id)
	}, progress); err != nil {
		resp.Diagnostics.AddError("refresh cloud", err.Error())
	}
}

// probe reads the cloud's sync state.
func probe(ctx context.Context, client *sdk.APIClient, id int64) (refresh.Probe, error) {
	var p refresh.Probe

	result, hresp, err := client.CloudsAPI.GetClouds(ctx, id).Execute()
	if errfmt.IsNotFound(hresp) {
		return p, fmt.Errorf("cloud %d not found", id)
	}

	if err != nil || hresp == nil || hresp.StatusCode != http.StatusOK || result == nil || result.Zone == nil {
		return p, fmt.Errorf("GET failed: %s", errfmt.ErrMsg(err, hresp))
	}

	z := result.Zone
	if z.Name != nil {
		p.Name = *z.Name
	}
	if z.Status != nil {
		p.Status = *z.Status
	}
	if msg := z.StatusMessage.Get(); msg != nil {
		p.StatusMessage = *msg
	}
	if t := z.StatusDate.Get(); t != nil {
		p.StatusDate = *t
	}
	if t := z.LastSync.Get(); t != nil {
		p.LastSync = *t
	}

	return p, nil
}
