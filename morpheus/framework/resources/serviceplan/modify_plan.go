// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package serviceplan

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/HPE/terraform-provider-hpe/morpheus/utils/clearable"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/tenancy"
)

var _ resource.ResourceWithModifyPlan = &Resource{}

// adoptionMarkers are the attributes ModifyPlan may plan as unknown to make
// Terraform run the one-time update that records an adopted plan's
// configuration (see clearable.Adopt). last_updated is read-only, so no
// configuration can set it and the update can always be planned; Update never
// sends it, and its value is read back.
var adoptionMarkers = []string{"last_updated"}

// ModifyPlan plans a clear for each optional attribute removed from the
// configuration since it was last applied (see clearableAttributes), and
// refuses a change Morpheus would ignore: one to a locked attribute of a plan
// that is not editable (see lockedAttributes).
//
// A plan adopted without a change, by an import whose configuration matches
// it, has never been applied, so nothing records what its configuration
// sets and a later removal of its region, tenants, disk limit or price sets
// would be left on the appliance. ModifyPlan plans one update for such a
// plan, which re-sends the values it already has and writes the record. An
// import whose configuration differs is an ordinary update, which applies
// the difference and writes the record itself.
func (r *Resource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	// Nothing to do on destroy.
	if req.Plan.Raw.IsNull() {
		return
	}

	// On create as well as on update.
	r.guardTenantIDs(ctx, req, resp)
	if resp.Diagnostics.HasError() {
		return
	}

	// Nothing to clear or lock on create.
	if req.State.Raw.IsNull() {
		return
	}

	_, diags := clearable.Plan(ctx, req, resp, clearableAttributes)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, diags = clearable.Adopt(ctx, req, resp, clearableAttributes, adoptionMarkers...)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Every update changes last_updated on the appliance. It keeps its prior
	// value in a plan that changes nothing, so that plan stays empty; once
	// anything is to be updated it is known only after the apply.
	if !resp.Plan.Raw.Equal(req.State.Raw) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("last_updated"), types.StringUnknown())...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	var plan, state ServicePlanModel
	resp.Diagnostics.Append(resp.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if changed := lockedChanges(plan, state); len(changed) != 0 {
		resp.Diagnostics.AddError(lockedChangesError(state.Id.ValueInt64(), changed))
	}
}

// guardTenantIDs refuses, at plan time, tenant_ids set by a tenant that is not
// the master tenant. Morpheus applies the tenants it is sent but never returns
// a plan's tenant permissions to a sub-tenant, so the list would read back
// empty after every apply and the apply would fail as an inconsistent result,
// with the access granted all the same. The configuration is checked, not the
// plan, which carries the prior value when the attribute is not set. When the
// caller's tenancy cannot be determined the plan goes ahead with a warning.
func (r *Resource) guardTenantIDs(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	var tenants types.Set

	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("tenant_ids"), &tenants)...)
	if resp.Diagnostics.HasError() || !setsTenants(tenants) || !r.Configured() {
		return
	}

	client, err := r.NewClient(ctx)
	if err != nil {
		return
	}

	isMaster, err := tenancy.CallerIsMaster(ctx, client)
	if err != nil {
		resp.Diagnostics.AddAttributeWarning(path.Root("tenant_ids"), "Could not validate tenant_ids at plan time",
			"Unable to determine whether the authenticated tenant is the master tenant, so tenant_ids was not "+
				"validated. If it is not, Morpheus grants the tenants access but does not report them back, and "+
				"the apply fails on the read-back. Error: "+err.Error())

		return
	}

	if !isMaster {
		resp.Diagnostics.AddAttributeError(path.Root("tenant_ids"), "tenant_ids requires the master tenant",
			"Morpheus returns a service plan's tenant permissions to the master tenant only. Set from another "+
				"tenant, the tenants are granted access but read back as none, so the plan can never match the "+
				"configuration. Manage tenant_ids with the master tenant's credentials, or leave it unset.")
	}
}

// setsTenants reports whether a configured tenant_ids names any tenant: known,
// not null and not empty.
func setsTenants(tenants types.Set) bool {
	return !tenants.IsNull() && !tenants.IsUnknown() && len(tenants.Elements()) != 0
}
