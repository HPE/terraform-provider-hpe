// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cyphersecret

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// sameObjectPlanModifier keeps the state's encoding of value_json when the
// configuration encodes the same object differently (key order, whitespace,
// number formatting), so that a re-encoding is not a change -- Terraform
// compares the strings, and only a computed attribute may plan a value other
// than the configured one. A configuration that no longer sets value_json
// plans null (the secret moved to another form); a different object plans the
// configured encoding.
type sameObjectPlanModifier struct{}

func (m sameObjectPlanModifier) Description(context.Context) string {
	return "A re-encoding of the same JSON object is not a change."
}

func (m sameObjectPlanModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m sameObjectPlanModifier) PlanModifyString(
	_ context.Context,
	req planmodifier.StringRequest,
	resp *planmodifier.StringResponse,
) {
	if req.ConfigValue.IsNull() {
		resp.PlanValue = types.StringNull()

		return
	}

	if req.ConfigValue.IsUnknown() || req.StateValue.IsNull() || req.StateValue.IsUnknown() {
		resp.PlanValue = req.ConfigValue

		return
	}

	cfg, errCfg := parseObject(req.ConfigValue.ValueString())
	state, errState := parseObject(req.StateValue.ValueString())

	if errCfg == nil && errState == nil && sameObject(cfg, state) {
		resp.PlanValue = req.StateValue

		return
	}

	resp.PlanValue = req.ConfigValue
}
