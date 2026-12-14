// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package serviceplan

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/clearable"
)

func int64Set(t *testing.T, ids ...int64) types.Set {
	t.Helper()

	vals := make([]attr.Value, 0, len(ids))
	for _, id := range ids {
		vals = append(vals, types.Int64Value(id))
	}

	s, diags := types.SetValue(types.Int64Type, vals)
	if diags.HasError() {
		t.Fatal(diags)
	}

	return s
}

func groupPerms(t *testing.T, all bool, ids ...int64) ResourcePermissionsValue {
	t.Helper()

	v, diags := NewResourcePermissionsValue(
		ResourcePermissionsValue{}.AttributeTypes(context.Background()),
		map[string]attr.Value{
			"all":       types.BoolValue(all),
			"group_ids": int64Set(t, ids...),
		},
	)
	if diags.HasError() {
		t.Fatal(diags)
	}

	return v
}

func setIDs(t *testing.T, s types.Set) []int64 {
	t.Helper()

	var ids []int64
	if diags := s.ElementsAs(context.Background(), &ids, false); diags.HasError() {
		t.Fatal(diags)
	}
	slices.Sort(ids)

	return ids
}

// The owning tenant is echoed in the tenant list and is left out of tenant_ids;
// the record's all flag and group ids become resource_permissions.
func TestUnitReadPermissionsLeavesOutTheOwner(t *testing.T) {
	t.Parallel()

	perms := &sdk.GetServicePlans200ResponseServicePlanPermissions{
		TenantPermissions: &sdk.GetServicePlans200ResponseServicePlanPermissionsTenantPermissions{
			Accounts: []int64{2, 1, 3},
		},
		ResourcePermissions: &sdk.GetServicePlans200ResponseServicePlanPermissionsResourcePermissions{
			All:     sdk.PtrBool(false),
			Account: &sdk.GetServicePlans200ResponseServicePlanPermissionsResourcePermissionsAccount{Id: sdk.PtrInt64(1)},
			Sites: []sdk.GetServicePlans200ResponseServicePlanPermissionsResourcePermissionsSitesInner{
				{Id: sdk.PtrInt64(7), Name: sdk.PtrString("Example Group")},
			},
		},
	}

	var state ServicePlanModel
	if diags := readPermissions(context.Background(), &state, perms); diags.HasError() {
		t.Fatal(diags)
	}

	if got := setIDs(t, state.TenantIds); !slices.Equal(got, []int64{2, 3}) {
		t.Errorf("tenant_ids = %v, want [2 3] (the owner, 1, left out)", got)
	}

	if state.ResourcePermissions.All.ValueBool() {
		t.Error("resource_permissions.all = true, want false")
	}

	if got := setIDs(t, state.ResourcePermissions.GroupIds); !slices.Equal(got, []int64{7}) {
		t.Errorf("resource_permissions.group_ids = %v, want [7]", got)
	}
}

// A plan without a permission record (seeded or synced by the appliance)
// reads as no tenants and a null resource_permissions.
func TestUnitReadPermissionsWithoutARecord(t *testing.T) {
	t.Parallel()

	for name, perms := range map[string]*sdk.GetServicePlans200ResponseServicePlanPermissions{
		"no permissions": nil,
		"empty object":   {},
		"owner only, tenants": {
			TenantPermissions: &sdk.GetServicePlans200ResponseServicePlanPermissionsTenantPermissions{Accounts: []int64{1}},
		},
	} {
		var state ServicePlanModel
		if diags := readPermissions(context.Background(), &state, perms); diags.HasError() {
			t.Fatal(diags)
		}

		if !state.ResourcePermissions.IsNull() {
			t.Errorf("%s: resource_permissions = %v, want null", name, state.ResourcePermissions)
		}

		if state.TenantIds.IsNull() || state.TenantIds.IsUnknown() {
			t.Errorf("%s: tenant_ids = %v, want an empty set (the caller settles its shape)", name, state.TenantIds)
		}
	}

	// Without a record there is no owner to leave out: every listed tenant stays.
	var state ServicePlanModel
	perms := &sdk.GetServicePlans200ResponseServicePlanPermissions{
		TenantPermissions: &sdk.GetServicePlans200ResponseServicePlanPermissionsTenantPermissions{Accounts: []int64{1, 2}},
	}
	if diags := readPermissions(context.Background(), &state, perms); diags.HasError() {
		t.Fatal(diags)
	}
	if got := setIDs(t, state.TenantIds); !slices.Equal(got, []int64{1, 2}) {
		t.Errorf("tenant_ids = %v, want [1 2]", got)
	}
}

// An empty set read back takes the planned value's shape: null when the plan
// was null (a cleared or never-configured tenant_ids), empty otherwise.
func TestUnitKeepEmptyShape(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	empty := int64Set(t)
	null := types.SetNull(types.Int64Type)

	if got := keepEmptyShape(ctx, null, empty); !got.IsNull() {
		t.Errorf("planned null, got empty: %v, want null", got)
	}

	if got := keepEmptyShape(ctx, empty, empty); got.IsNull() || len(got.Elements()) != 0 {
		t.Errorf("planned empty, got empty: %v, want empty", got)
	}

	// Not configured on create, so unknown in the plan: null, the same shape
	// an import of the plan reads, not an empty list.
	if got := keepEmptyShape(ctx, types.SetUnknown(types.Int64Type), empty); !got.IsNull() {
		t.Errorf("planned unknown, got empty: %v, want null", got)
	}

	if got := keepEmptyShape(ctx, null, int64Set(t, 4)); len(got.Elements()) != 1 {
		t.Errorf("planned null, got [4]: %v, want [4]", got)
	}
}

// On update the group permissions go with the tenants whenever either is
// sent, so the owner's record survives the tenant update; a cleared tenant_ids
// is an explicit empty list.
func TestUnitPermissionsForUpdateSendsGroupsWithTenants(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	plan := ServicePlanModel{
		TenantIds:           int64Set(t, 2),
		ResourcePermissions: groupPerms(t, false, 7),
	}

	perms, diags := permissionsForUpdate(ctx, plan, clearable.Pending{}, nil)
	if diags.HasError() {
		t.Fatal(diags)
	}

	body, err := json.Marshal(perms)
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{`"accounts":[2]`, `"all":false`, `"sites":[{"id":7}]`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("update permissions %s: missing %s", body, want)
		}
	}

	// Clearing the tenants: an empty list, not an omitted one, so the
	// appliance removes them; the groups still go along.
	plan.TenantIds = types.SetNull(types.Int64Type)
	plan.ResourcePermissions = groupPerms(t, true)
	pending := clearable.Pending{"tenant_ids": clearable.Attribute{Name: "tenant_ids", Mode: clearable.Clear}}

	perms, diags = permissionsForUpdate(ctx, plan, pending, nil)
	if diags.HasError() {
		t.Fatal(diags)
	}

	body, err = json.Marshal(perms)
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{`"accounts":[]`, `"all":true`, `"sites":[]`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("update permissions (cleared tenants) %s: missing %s", body, want)
		}
	}

	// Nothing known, nothing pending: nothing sent.
	plan.ResourcePermissions = NewResourcePermissionsValueUnknown()
	perms, diags = permissionsForUpdate(ctx, plan, clearable.Pending{}, nil)
	if diags.HasError() {
		t.Fatal(diags)
	}
	if perms != nil {
		t.Errorf("update permissions with nothing to send = %+v, want nil", perms)
	}
}

// On create, unknown permissions are not sent (the appliance offers the plan
// in every group); configured ones are.
func TestUnitPermissionsForCreate(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	perms, diags := permissionsForCreate(ctx, ServicePlanModel{
		TenantIds:           types.SetUnknown(types.Int64Type),
		ResourcePermissions: NewResourcePermissionsValueUnknown(),
	})
	if diags.HasError() {
		t.Fatal(diags)
	}
	if perms != nil {
		t.Errorf("create permissions with nothing configured = %+v, want nil", perms)
	}

	perms, diags = permissionsForCreate(ctx, ServicePlanModel{
		TenantIds:           int64Set(t, 2, 3),
		ResourcePermissions: NewResourcePermissionsValueUnknown(),
	})
	if diags.HasError() {
		t.Fatal(diags)
	}

	body, err := json.Marshal(perms)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "resourcePermissions") || !strings.Contains(string(body), `"accounts":[2,3]`) {
		t.Errorf("create permissions with tenants only = %s", body)
	}
}

// A plan that is not editable refuses a change to a locked attribute and
// allows the others; an editable plan locks nothing.
func TestUnitLockedChanges(t *testing.T) {
	t.Parallel()

	state := ServicePlanModel{
		Editable:   types.BoolValue(false),
		Name:       types.StringValue("locked"),
		MaxGpus:    types.Int64Value(1),
		Visibility: types.StringValue("public"),
		TenantIds:  types.SetNull(types.Int64Type),
	}

	plan := state
	plan.Name = types.StringValue("renamed")
	plan.MaxGpus = types.Int64Value(2)
	plan.Visibility = types.StringValue("private") // not locked
	plan.TenantIds = int64Set(t, 2)                // not locked

	if got := lockedChanges(plan, state); !slices.Equal(got, []string{"name", "max_gpus"}) {
		t.Errorf("lockedChanges = %v, want [name max_gpus]", got)
	}

	// An unknown planned value is not a change.
	plan.MaxGpus = types.Int64Unknown()
	if got := lockedChanges(plan, state); !slices.Equal(got, []string{"name"}) {
		t.Errorf("lockedChanges with an unknown = %v, want [name]", got)
	}

	// Editable: nothing is locked.
	state.Editable = types.BoolValue(true)
	if got := lockedChanges(plan, state); got != nil {
		t.Errorf("lockedChanges of an editable plan = %v, want none", got)
	}

	// Flipping editable replaces the plan, so the locked values are not checked.
	state.Editable = types.BoolValue(false)
	plan.Editable = types.BoolValue(true)
	if got := lockedChanges(plan, state); got != nil {
		t.Errorf("lockedChanges when editable is replaced = %v, want none", got)
	}

	summary, detail := lockedChangesError(12, []string{"name", "max_gpus"})
	if !strings.Contains(detail, "service plan 12") || !strings.Contains(detail, "name, max_gpus") || summary == "" {
		t.Errorf("lockedChangesError = %q / %q", summary, detail)
	}

	// The plan may have been imported or seeded, not created by this resource.
	if strings.Contains(detail, "was created with") {
		t.Errorf("lockedChangesError says how the plan came to be locked, which it cannot know: %q", detail)
	}
}

// A plan whose editability is not in state yet (state written before the
// attribute existed) locks nothing: the check would otherwise refuse changes
// to plans it knows nothing about.
func TestUnitLockedChangesWithoutEditableInState(t *testing.T) {
	t.Parallel()

	for name, editable := range map[string]types.Bool{"null": types.BoolNull(), "unknown": types.BoolUnknown()} {
		state := ServicePlanModel{Editable: editable, Name: types.StringValue("a"), MaxGpus: types.Int64Value(1)}
		plan := state
		plan.Name = types.StringValue("b")
		plan.MaxGpus = types.Int64Value(2)

		if got := lockedChanges(plan, state); got != nil {
			t.Errorf("editable %s in state: lockedChanges = %v, want none", name, got)
		}
	}

	// A locked plan refuses the clear of a locked attribute too: region_code
	// removed from the configuration is planned null.
	state := ServicePlanModel{
		Editable: types.BoolValue(false), RegionCode: types.StringValue("us-east-1"), MaxDisks: types.Int64Value(4),
	}
	plan := state
	plan.RegionCode = types.StringNull()
	plan.MaxDisks = types.Int64Null()

	if got := lockedChanges(plan, state); !slices.Equal(got, []string{"max_disks", "region_code"}) {
		t.Errorf("clears on a locked plan: lockedChanges = %v, want [max_disks region_code]", got)
	}
}

// When the tenants are sent and the plan carries no group permissions, the
// ones the plan has on the appliance are read and sent with them. A tenant
// update deletes the provider's permission record, the one that carries the
// groups, and it is recreated only from the group permissions in the same
// request: sending the tenants alone would lose them. That is the state of a
// plan made with -refresh=false from state that predates resource_permissions.
func TestUnitPermissionsForUpdateReadsGroupsWhenThePlanHasNone(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	restricted := false

	calls := 0
	current := func(context.Context) (*bool, []int64, bool, diag.Diagnostics) {
		calls++

		return &restricted, []int64{5, 6}, true, nil
	}

	for name, groups := range map[string]ResourcePermissionsValue{
		"null":    NewResourcePermissionsValueNull(),
		"unknown": NewResourcePermissionsValueUnknown(),
	} {
		plan := ServicePlanModel{TenantIds: int64Set(t, 2), ResourcePermissions: groups}

		perms, diags := permissionsForUpdate(ctx, plan, clearable.Pending{}, current)
		if diags.HasError() {
			t.Fatal(diags)
		}

		body, err := json.Marshal(perms)
		if err != nil {
			t.Fatal(err)
		}

		for _, want := range []string{`"accounts":[2]`, `"all":false`, `{"id":5}`, `{"id":6}`} {
			if !strings.Contains(string(body), want) {
				t.Errorf("groups %s in the plan: %s is missing %s", name, body, want)
			}
		}
	}

	if calls != 2 {
		t.Errorf("current group permissions read %d times, want once per update", calls)
	}

	// Clearing the tenants is a tenant update too.
	plan := ServicePlanModel{TenantIds: types.SetNull(types.Int64Type), ResourcePermissions: NewResourcePermissionsValueNull()}
	pending := clearable.Pending{"tenant_ids": clearable.Attribute{Name: "tenant_ids", Mode: clearable.Clear}}

	perms, diags := permissionsForUpdate(ctx, plan, pending, current)
	if diags.HasError() {
		t.Fatal(diags)
	}

	body, err := json.Marshal(perms)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(body), `"accounts":[]`) || !strings.Contains(string(body), `"resourcePermissions"`) {
		t.Errorf("tenants cleared: %s, want the empty tenant list and the group permissions", body)
	}
}

// The current group permissions are read only when they are needed: not when
// the plan knows them, and not when no tenants are sent. A plan that has no
// record on the appliance sends the tenants alone, there being nothing to
// lose, and a failed read stops the update rather than risking the groups.
func TestUnitPermissionsForUpdateReadsGroupsOnlyWhenNeeded(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	unexpected := func(context.Context) (*bool, []int64, bool, diag.Diagnostics) {
		t.Error("the current group permissions were read when the plan already had what it needed")

		return nil, nil, false, nil
	}

	// Groups known in the plan.
	plan := ServicePlanModel{TenantIds: int64Set(t, 2), ResourcePermissions: groupPerms(t, false, 5)}
	if _, diags := permissionsForUpdate(ctx, plan, clearable.Pending{}, unexpected); diags.HasError() {
		t.Fatal(diags)
	}

	// No tenants to send.
	plan = ServicePlanModel{TenantIds: types.SetUnknown(types.Int64Type), ResourcePermissions: NewResourcePermissionsValueNull()}

	perms, diags := permissionsForUpdate(ctx, plan, clearable.Pending{}, unexpected)
	if diags.HasError() || perms != nil {
		t.Errorf("nothing to send: perms = %+v, diagnostics %v", perms, diags)
	}

	// No record on the appliance: the tenants go alone.
	none := func(context.Context) (*bool, []int64, bool, diag.Diagnostics) { return nil, nil, false, nil }
	plan = ServicePlanModel{TenantIds: int64Set(t, 2), ResourcePermissions: NewResourcePermissionsValueNull()}

	perms, diags = permissionsForUpdate(ctx, plan, clearable.Pending{}, none)
	if diags.HasError() {
		t.Fatal(diags)
	}

	body, err := json.Marshal(perms)
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(body), "resourcePermissions") || !strings.Contains(string(body), `"accounts":[2]`) {
		t.Errorf("no record on the appliance: %s, want the tenants alone", body)
	}

	// The read fails: the update is stopped.
	failing := func(context.Context) (*bool, []int64, bool, diag.Diagnostics) {
		var d diag.Diagnostics

		d.AddError("update service plan resource", "reading failed")

		return nil, nil, false, d
	}

	perms, diags = permissionsForUpdate(ctx, plan, clearable.Pending{}, failing)
	if !diags.HasError() || perms != nil {
		t.Errorf("failed read: perms = %+v, diagnostics %v, want an error and nothing sent", perms, diags)
	}
}

// currentGroupPermissions reads the record of the provider's tenant from the
// plan as the appliance has it now.
func TestUnitCurrentGroupPermissions(t *testing.T) {
	t.Parallel()

	serve := func(body string, status int) *sdk.APIClient {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/service-plans/7" {
				t.Errorf("unexpected path %s", r.URL.Path)
			}

			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)

		cfg := sdk.NewConfiguration()
		cfg.Servers = sdk.ServerConfigurations{{URL: srv.URL}}

		return sdk.NewAPIClient(cfg)
	}

	ctx := context.Background()
	plan := func(permissions string) string {
		return `{"servicePlan":{"id":7,"name":"p","code":"p","config":{}` + permissions + `}}`
	}

	all, groups, found, diags := currentGroupPermissions(serve(plan(
		`,"permissions":{"resourcePermissions":{"all":false,"account":{"id":1},"sites":[{"id":5,"name":"a"},{"id":6,"name":"b"}]}}`),
		http.StatusOK), 7)(ctx)
	if diags.HasError() || !found || all == nil || *all || !slices.Equal(groups, []int64{5, 6}) {
		t.Errorf("restricted to two groups: all=%v groups=%v found=%v diagnostics=%v", all, groups, found, diags)
	}

	_, groups, found, diags = currentGroupPermissions(serve(plan(
		`,"permissions":{"resourcePermissions":{"all":true}}`), http.StatusOK), 7)(ctx)
	if diags.HasError() || !found || groups == nil || len(groups) != 0 {
		t.Errorf("every group: groups=%v (want an empty, non-nil list) found=%v diagnostics=%v", groups, found, diags)
	}

	for name, body := range map[string]string{
		"no permissions":              plan(``),
		"tenants but no group record": plan(`,"permissions":{"tenantPermissions":{"accounts":[2]}}`),
	} {
		if _, _, found, diags := currentGroupPermissions(serve(body, http.StatusOK), 7)(ctx); diags.HasError() || found {
			t.Errorf("%s: found=%v diagnostics=%v, want not found and no error", name, found, diags)
		}
	}

	failing := serve(`{"success":false}`, http.StatusInternalServerError)
	if _, _, _, diags := currentGroupPermissions(failing, 7)(ctx); !diags.HasError() {
		t.Error("failed read: want an error")
	}
}

// setsTenants: only a known, non-empty tenant_ids is checked against the
// caller's tenancy; an unset, unknown or empty one needs no check.
func TestUnitSetsTenants(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		tenants types.Set
		want    bool
	}{
		"tenants":       {int64Set(t, 2, 3), true},
		"empty list":    {int64Set(t), false},
		"not set":       {types.SetNull(types.Int64Type), false},
		"not known yet": {types.SetUnknown(types.Int64Type), false},
	} {
		if got := setsTenants(tc.tenants); got != tc.want {
			t.Errorf("%s: setsTenants = %v, want %v", name, got, tc.want)
		}
	}
}
