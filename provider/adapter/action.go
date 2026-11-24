// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package adapter

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/provider"
)

// ActionAdapter wraps a Terraform Plugin Framework action and adapts it to
// work as a child action within a parent provider architecture, as
// ResourceAdapter does for resources.
//
// Key transformations performed by the adapter:
//
// 1. Metadata: Transforms the action TypeName by prepending the child
// provider's TypeName.
//
// 2. Configure: Extracts the child provider's configuration data from the
// parent provider's ConfigureRequest.ProviderData map.
type ActionAdapter struct {
	in       action.Action
	provider provider.Provider // we need the provider so we can access its name from metadata

	withConfigure        action.ActionWithConfigure
	withConfigValidators action.ActionWithConfigValidators
	withModifyPlan       action.ActionWithModifyPlan
	withValidateConfig   action.ActionWithValidateConfig
}

var (
	_ action.Action                     = &ActionAdapter{}
	_ action.ActionWithConfigure        = &ActionAdapter{}
	_ action.ActionWithConfigValidators = &ActionAdapter{}
	_ action.ActionWithModifyPlan       = &ActionAdapter{}
	_ action.ActionWithValidateConfig   = &ActionAdapter{}
)

func NewActionAdapter(in action.Action, p provider.Provider) *ActionAdapter {
	a := &ActionAdapter{in: in, provider: p}
	a.withConfigure, _ = in.(action.ActionWithConfigure)
	a.withConfigValidators, _ = in.(action.ActionWithConfigValidators)
	a.withModifyPlan, _ = in.(action.ActionWithModifyPlan)
	a.withValidateConfig, _ = in.(action.ActionWithValidateConfig)

	return a
}

func NewAdaptedAction(in action.Action, p provider.Provider) action.Action {
	return NewActionAdapter(in, p)
}

// Metadata transforms the action name by prepending the child provider's
// TypeName.
func (a *ActionAdapter) Metadata(
	ctx context.Context,
	req action.MetadataRequest,
	resp *action.MetadataResponse,
) {
	providerMetaResp := &provider.MetadataResponse{}
	a.provider.Metadata(ctx, provider.MetadataRequest{}, providerMetaResp)

	req.ProviderTypeName = req.ProviderTypeName + "_" + providerMetaResp.TypeName
	a.in.Metadata(ctx, req, resp)
}

func (a *ActionAdapter) Schema(
	ctx context.Context,
	req action.SchemaRequest,
	resp *action.SchemaResponse,
) {
	a.in.Schema(ctx, req, resp)
}

func (a *ActionAdapter) Invoke(
	ctx context.Context,
	req action.InvokeRequest,
	resp *action.InvokeResponse,
) {
	a.in.Invoke(ctx, req, resp)
}

// Configure hands the wrapped action the child provider's configure data,
// picked out of the parent's map by the child's TypeName.
func (a *ActionAdapter) Configure(
	ctx context.Context,
	req action.ConfigureRequest,
	resp *action.ConfigureResponse,
) {
	if a.withConfigure == nil {
		return
	}

	if providerData, ok := req.ProviderData.(map[string]any); ok {
		metaResp := &provider.MetadataResponse{}
		a.provider.Metadata(ctx, provider.MetadataRequest{}, metaResp)

		childData, exists := providerData[metaResp.TypeName]
		if !exists {
			resp.Diagnostics.AddError(
				"Missing provider configuration",
				fmt.Sprintf(
					"The %q provider block is required but was not found in the provider configuration.",
					metaResp.TypeName,
				),
			)

			return
		}

		req.ProviderData = childData
	}

	a.withConfigure.Configure(ctx, req, resp)
}

func (a *ActionAdapter) ConfigValidators(ctx context.Context) []action.ConfigValidator {
	if a.withConfigValidators == nil {
		return nil
	}

	return a.withConfigValidators.ConfigValidators(ctx)
}

func (a *ActionAdapter) ModifyPlan(
	ctx context.Context,
	req action.ModifyPlanRequest,
	resp *action.ModifyPlanResponse,
) {
	if a.withModifyPlan == nil {
		return
	}

	a.withModifyPlan.ModifyPlan(ctx, req, resp)
}

func (a *ActionAdapter) ValidateConfig(
	ctx context.Context,
	req action.ValidateConfigRequest,
	resp *action.ValidateConfigResponse,
) {
	if a.withValidateConfig == nil {
		return
	}

	a.withValidateConfig.ValidateConfig(ctx, req, resp)
}
