// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package serviceplan

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/clearable"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/errfmt"
)

// A service plan's permissions on the appliance are two things, carried
// together in the API's permissions object:
//
//   - tenantPermissions.accounts — the tenants that can see a private plan
//     (visibility = private). The API lists every tenant with a permission
//     record, the provider's own included, since its record is what carries
//     the group permissions; the resource lists only the other tenants
//     (tenant_ids).
//   - resourcePermissions — the record of the tenant the provider is signed
//     in as (the API returns the caller's, not the plan owner's): whether the
//     plan is offered in every group (all) or in the listed groups (sites).
//     Keyed by `all` on the wire; `allSites: false` is ignored by the
//     appliance, so `all` is the key that can restrict a plan to its groups.
//
// The provider's tenant and the plan's owner are the same for every plan the
// provider creates. For a plan another tenant owns (an imported one) they
// differ: the owner then appears in tenant_ids, and Morpheus applies
// permission changes to a private plan only for its owner, so the resource
// should be managed with the owning tenant's credentials.
//
// The tenant update deletes every permission record whose tenant is not in
// the new list — the provider's own included — so the resource permissions
// are sent whenever the tenants are, and the record is recreated from them.
// When the plan carries none (state written before the attribute existed and
// not refreshed since), Update reads the current ones first; see
// currentGroupPermissions.

// permissionsPayload is what is to be sent, independent of the create and
// update request types.
type permissionsPayload struct {
	sendTenants bool
	tenants     []int64 // non-nil when sendTenants: an empty list clears
	sendGroups  bool
	all         *bool
	groups      []int64
}

// isEmpty reports whether nothing is to be sent.
func (p permissionsPayload) isEmpty() bool {
	return !p.sendTenants && !p.sendGroups
}

// groupPermissions reads the planned resource_permissions when they are known.
func groupPermissions(ctx context.Context, plan ServicePlanModel, payload *permissionsPayload) diag.Diagnostics {
	var diags diag.Diagnostics

	rp := plan.ResourcePermissions
	if rp.IsNull() || rp.IsUnknown() {
		return diags
	}

	payload.sendGroups = true
	payload.groups = []int64{}

	if !rp.All.IsNull() && !rp.All.IsUnknown() {
		payload.all = rp.All.ValueBoolPointer()
	}

	if !rp.GroupIds.IsNull() && !rp.GroupIds.IsUnknown() {
		diags.Append(rp.GroupIds.ElementsAs(ctx, &payload.groups, false)...)
	}

	return diags
}

// permissionsForCreate returns the permissions to send on create: the tenants
// when configured and the group permissions when configured. Nil when neither
// is — the appliance then offers the plan in every group.
func permissionsForCreate(
	ctx context.Context,
	plan ServicePlanModel,
) (*sdk.AddServicePlansRequestServicePlanPermissions, diag.Diagnostics) {
	var payload permissionsPayload

	diags := groupPermissions(ctx, plan, &payload)
	if diags.HasError() {
		return nil, diags
	}

	if !plan.TenantIds.IsNull() && !plan.TenantIds.IsUnknown() {
		payload.sendTenants = true
		payload.tenants = []int64{}
		diags.Append(plan.TenantIds.ElementsAs(ctx, &payload.tenants, false)...)
		if diags.HasError() {
			return nil, diags
		}
	}

	if payload.isEmpty() {
		return nil, diags
	}

	perms := &sdk.AddServicePlansRequestServicePlanPermissions{}
	if payload.sendTenants {
		perms.TenantPermissions = &sdk.AddServicePlansRequestServicePlanPermissionsTenantPermissions{
			Accounts: payload.tenants,
		}
	}

	if payload.sendGroups {
		sites := make([]sdk.AddServicePlansRequestServicePlanPermissionsResourcePermissionsSitesInner, 0, len(payload.groups))
		for _, id := range payload.groups {
			sites = append(sites, sdk.AddServicePlansRequestServicePlanPermissionsResourcePermissionsSitesInner{Id: sdk.PtrInt64(id)})
		}

		perms.ResourcePermissions = &sdk.AddServicePlansRequestServicePlanPermissionsResourcePermissions{
			All:   payload.all,
			Sites: sites,
		}
	}

	return perms, diags
}

// currentGroups reads the group permissions the plan has on the appliance
// right now. It is what permissionsForUpdate falls back on when the tenants
// are to be sent and the plan carries no group permissions; found is false
// when the plan has no permission record for the provider's tenant.
type currentGroups func(ctx context.Context) (all *bool, groups []int64, found bool, diags diag.Diagnostics)

// currentGroupPermissions returns a currentGroups that reads the plan from
// the appliance.
func currentGroupPermissions(client *sdk.APIClient, id int64) currentGroups {
	return func(ctx context.Context) (*bool, []int64, bool, diag.Diagnostics) {
		var diags diag.Diagnostics

		sp, hresp, err := client.ServicePlansAPI.GetServicePlans(ctx, id).Execute()
		if err != nil || hresp == nil || hresp.StatusCode != http.StatusOK || sp == nil || sp.ServicePlan == nil {
			diags.AddError("update service plan resource",
				fmt.Sprintf("service plan %d: reading its current group permissions, which have to be sent with "+
					"the tenants so that they are not lost, failed: %s", id, errfmt.ErrMsg(err, hresp)))

			return nil, nil, false, diags
		}

		perms := sp.ServicePlan.Permissions
		if perms == nil || perms.ResourcePermissions == nil {
			return nil, nil, false, diags
		}

		groups := make([]int64, 0, len(perms.ResourcePermissions.Sites))
		for _, s := range perms.ResourcePermissions.Sites {
			if s.Id != nil {
				groups = append(groups, *s.Id)
			}
		}

		return perms.ResourcePermissions.All, groups, true, diags
	}
}

// permissionsForUpdate returns the permissions to send on update: the tenants
// when known or being cleared (an empty list), and the group permissions
// whenever they are known, so the provider's permission record survives a
// tenant update. Nil when neither is to be sent.
//
// resource_permissions is computed, so it is normally known once the plan
// exists. It is null in a plan made from state that predates the attribute
// and was not refreshed (-refresh=false); the tenants would then go alone and
// the appliance would delete the record that carries the groups. In that case
// the current group permissions are read with current and sent as they are.
func permissionsForUpdate(
	ctx context.Context,
	plan ServicePlanModel,
	pending clearable.Pending,
	current currentGroups,
) (*sdk.UpdateServicePlansRequestServicePlanPermissions, diag.Diagnostics) {
	var payload permissionsPayload

	diags := groupPermissions(ctx, plan, &payload)
	if diags.HasError() {
		return nil, diags
	}

	tenants, sendTenants, tdiags := pending.Int64s(ctx, "tenant_ids", plan.TenantIds)
	diags.Append(tdiags...)
	if diags.HasError() {
		return nil, diags
	}

	if sendTenants {
		payload.sendTenants = true
		payload.tenants = tenants
		if payload.tenants == nil {
			payload.tenants = []int64{}
		}
	}

	if payload.sendTenants && !payload.sendGroups && current != nil {
		all, groups, found, cdiags := current(ctx)
		diags.Append(cdiags...)
		if diags.HasError() {
			return nil, diags
		}

		if found {
			payload.sendGroups = true
			payload.all = all
			payload.groups = groups
		}
	}

	if payload.isEmpty() {
		return nil, diags
	}

	perms := &sdk.UpdateServicePlansRequestServicePlanPermissions{}
	if payload.sendTenants {
		perms.TenantPermissions = &sdk.UpdateServicePlansRequestServicePlanPermissionsTenantPermissions{
			Accounts: payload.tenants,
		}
	}

	if payload.sendGroups {
		sites := make([]sdk.UpdateServicePlansRequestServicePlanPermissionsResourcePermissionsSitesInner, 0, len(payload.groups))
		for _, id := range payload.groups {
			sites = append(sites, sdk.UpdateServicePlansRequestServicePlanPermissionsResourcePermissionsSitesInner{Id: sdk.PtrInt64(id)})
		}

		perms.ResourcePermissions = &sdk.UpdateServicePlansRequestServicePlanPermissionsResourcePermissions{
			All:   payload.all,
			Sites: sites,
		}
	}

	return perms, diags
}

// readPermissions maps the response's permissions onto the model. tenant_ids
// is the tenant list without the provider's own tenant (the account of the
// resource permission record, which the API returns for the caller), as a set
// that is empty rather than null; the caller settles that shape against the
// planned or prior value with keepEmptyShape. resource_permissions is the
// record's all flag and group ids, or null when the plan has no record for
// the provider's tenant (a plan seeded or synced by the appliance).
func readPermissions(
	ctx context.Context,
	state *ServicePlanModel,
	perms *sdk.GetServicePlans200ResponseServicePlanPermissions,
) diag.Diagnostics {
	var diags diag.Diagnostics

	// The tenant the record belongs to: the one the provider is signed in as.
	var ownTenant *int64
	state.ResourcePermissions = NewResourcePermissionsValueNull()

	if perms != nil && perms.ResourcePermissions != nil {
		rp := perms.ResourcePermissions
		if rp.Account != nil {
			ownTenant = rp.Account.Id
		}

		groupVals := make([]attr.Value, 0, len(rp.Sites))
		for _, s := range rp.Sites {
			if s.Id != nil {
				groupVals = append(groupVals, types.Int64Value(*s.Id))
			}
		}

		groups, gdiags := types.SetValue(types.Int64Type, groupVals)
		diags.Append(gdiags...)

		value, vdiags := NewResourcePermissionsValue(
			ResourcePermissionsValue{}.AttributeTypes(ctx),
			map[string]attr.Value{
				"all":       types.BoolValue(rp.All != nil && *rp.All),
				"group_ids": groups,
			},
		)
		diags.Append(vdiags...)
		state.ResourcePermissions = value
	}

	tenantVals := []attr.Value{}
	if perms != nil && perms.TenantPermissions != nil {
		for _, id := range perms.TenantPermissions.Accounts {
			if ownTenant != nil && id == *ownTenant {
				continue
			}

			tenantVals = append(tenantVals, types.Int64Value(id))
		}
	}

	tenants, tdiags := types.SetValue(types.Int64Type, tenantVals)
	diags.Append(tdiags...)
	state.TenantIds = tenants

	return diags
}

// keepEmptyShape returns the set read from the appliance, except that an
// empty one takes the shape of the planned (or prior) value when that is null
// or not yet known: the appliance has no distinction between "no tenants" and
// "none configured", and Terraform requires the applied value to match a
// planned null — which is what a cleared tenant_ids plans as. A plan created
// without tenant_ids has it unknown, and reads null too, the same shape an
// import of that plan gives; only a configured empty list reads as empty.
func keepEmptyShape(ctx context.Context, planned, got types.Set) types.Set {
	if got.IsNull() || got.IsUnknown() || len(got.Elements()) != 0 {
		return got
	}

	if planned.IsNull() || planned.IsUnknown() {
		return types.SetNull(got.ElementType(ctx))
	}

	return got
}

// lockedAttributes are the attributes Morpheus binds on an update only when
// the plan is editable. The others — the price sets, the permissions and the
// config ranges and size types — are applied whatever the flag; visibility is
// too, but only for the master tenant on its own or an ownerless plan (see
// the Editable section of the docs).
var lockedAttributes = []struct {
	name string
	get  func(m ServicePlanModel) attr.Value
}{
	{"name", func(m ServicePlanModel) attr.Value { return m.Name }},
	{"code", func(m ServicePlanModel) attr.Value { return m.Code }},
	{"description", func(m ServicePlanModel) attr.Value { return m.Description }},
	{"provision_type_code", func(m ServicePlanModel) attr.Value { return m.ProvisionTypeCode }},
	{"max_memory", func(m ServicePlanModel) attr.Value { return m.MaxMemory }},
	{"max_storage", func(m ServicePlanModel) attr.Value { return m.MaxStorage }},
	{"max_cores", func(m ServicePlanModel) attr.Value { return m.MaxCores }},
	{"max_cpu", func(m ServicePlanModel) attr.Value { return m.MaxCpu }},
	{"max_gpus", func(m ServicePlanModel) attr.Value { return m.MaxGpus }},
	{"max_disks", func(m ServicePlanModel) attr.Value { return m.MaxDisks }},
	{"cores_per_socket", func(m ServicePlanModel) attr.Value { return m.CoresPerSocket }},
	{"custom_cpu", func(m ServicePlanModel) attr.Value { return m.CustomCpu }},
	{"custom_cores", func(m ServicePlanModel) attr.Value { return m.CustomCores }},
	{"custom_max_memory", func(m ServicePlanModel) attr.Value { return m.CustomMaxMemory }},
	{"custom_max_storage", func(m ServicePlanModel) attr.Value { return m.CustomMaxStorage }},
	{"custom_max_data_storage", func(m ServicePlanModel) attr.Value { return m.CustomMaxDataStorage }},
	{"add_volumes", func(m ServicePlanModel) attr.Value { return m.AddVolumes }},
	{"sort_order", func(m ServicePlanModel) attr.Value { return m.SortOrder }},
	{"region_code", func(m ServicePlanModel) attr.Value { return m.RegionCode }},
}

// lockedChanges returns the names of the locked attributes whose planned
// value is known and differs from the state, for a plan that is not editable.
// Empty when the plan is editable (or its editability is not yet known), and
// when the plan is being replaced: a change to editable itself replaces it, so
// the new plan is created with the planned values.
func lockedChanges(plan, state ServicePlanModel) []string {
	if state.Editable.IsNull() || state.Editable.IsUnknown() || state.Editable.ValueBool() {
		return nil
	}
	if !plan.Editable.IsUnknown() && !plan.Editable.Equal(state.Editable) {
		return nil
	}

	var changed []string
	for _, a := range lockedAttributes {
		p := a.get(plan)
		if p.IsUnknown() || p.Equal(a.get(state)) {
			continue
		}

		changed = append(changed, a.name)
	}

	return changed
}

// lockedChangesError is the diagnostic for a change to a plan that is not
// editable.
func lockedChangesError(id int64, changed []string) (string, string) {
	return "service plan is not editable",
		fmt.Sprintf("service plan %d is not editable (editable = false), and Morpheus ignores changes to its "+
			"%s. Its price sets, permissions and ranges can still be changed (and its visibility by the master "+
			"tenant on its own or an ownerless plan); for anything else, replace the plan (set editable = true, "+
			"or taint it).", id, strings.Join(changed, ", "))
}
