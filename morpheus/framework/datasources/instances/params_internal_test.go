// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package instances

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// emptyModel is a configuration with nothing set, which is what an empty
// `data "hpe_morpheus_instances" "x" {}` block produces.
func emptyModel() InstancesModel {
	return InstancesModel{
		AgentInstalled:   types.BoolNull(),
		AllLabels:        types.SetNull(types.StringType),
		CloudId:          types.Int64Null(),
		ContainerId:      types.SetNull(types.Int64Type),
		CreatedById:      types.Int64Null(),
		Deleted:          types.BoolNull(),
		Description:      types.SetNull(types.StringType),
		Direction:        types.StringNull(),
		Environment:      types.StringNull(),
		ExpireDate:       types.StringNull(),
		ExpireDateMin:    types.StringNull(),
		ExpireDays:       types.StringNull(),
		ExpireDaysMin:    types.StringNull(),
		GroupId:          types.Int64Null(),
		IncludeSystem:    types.BoolNull(),
		IncludeTenants:   types.BoolNull(),
		InstanceCategory: types.SetNull(types.StringType),
		InstanceId:       types.SetNull(types.Int64Type),
		InstanceLevel:    types.StringNull(),
		InstanceType:     types.StringNull(),
		Labels:           types.SetNull(types.StringType),
		LastUpdated:      types.StringNull(),
		ParentServerId:   types.Int64Null(),
		Phrase:           types.StringNull(),
		PlanCode:         types.SetNull(types.StringType),
		PlanId:           types.Int64Null(),
		PlanName:         types.SetNull(types.StringType),
		ServerId:         types.Int64Null(),
		ShowDeleted:      types.BoolNull(),
		ShutdownDate:     types.StringNull(),
		ShutdownDateMin:  types.StringNull(),
		ShutdownDays:     types.StringNull(),
		ShutdownDaysMin:  types.StringNull(),
		Sort:             types.StringNull(),
		Status:           types.StringNull(),
		TenantId:         types.Int64Null(),
		Uuid:             types.SetNull(types.StringType),
	}
}

func strSet(t *testing.T, values ...string) types.Set {
	t.Helper()

	vals := make([]attr.Value, 0, len(values))
	for _, v := range values {
		vals = append(vals, types.StringValue(v))
	}

	set, d := types.SetValue(types.StringType, vals)
	if d.HasError() {
		t.Fatalf("building the fixture failed: %v", d)
	}

	return set
}

func int64Set(t *testing.T, values ...int64) types.Set {
	t.Helper()

	vals := make([]attr.Value, 0, len(values))
	for _, v := range values {
		vals = append(vals, types.Int64Value(v))
	}

	set, d := types.SetValue(types.Int64Type, vals)
	if d.HasError() {
		t.Fatalf("building the fixture failed: %v", d)
	}

	return set
}

// An empty configuration maps to no query parameters at all: nothing may be
// forwarded that the user did not set, or the server would filter on it.
func TestBuildServerSideParamsOmitsUnsetArguments(t *testing.T) {
	t.Parallel()

	var diags diag.Diagnostics

	config := emptyModel()
	p := buildServerSideParams(context.Background(), &config, &diags)

	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}

	if !reflect.DeepEqual(p, serverSideParams{}) {
		t.Errorf("params = %+v, want all unset", p)
	}
}

// false must be forwarded, not mistaken for unset. agent_installed = false
// selects instances without the agent, which is a different query from not
// filtering at all; deleted = false likewise.
func TestBuildServerSideParamsForwardsFalse(t *testing.T) {
	t.Parallel()

	var diags diag.Diagnostics

	config := emptyModel()
	config.AgentInstalled = types.BoolValue(false)
	config.IncludeSystem = types.BoolValue(false)

	p := buildServerSideParams(context.Background(), &config, &diags)

	if p.agentInstalled == nil || *p.agentInstalled {
		t.Errorf("agent_installed = %v, want false", p.agentInstalled)
	}

	if p.includeSystem == nil || *p.includeSystem {
		t.Errorf("include_system = %v, want false", p.includeSystem)
	}
}

// The repeatable arguments are forwarded as the API's repeated query
// parameters, so an instance matching any value is returned.
func TestBuildServerSideParamsRepeatableArguments(t *testing.T) {
	t.Parallel()

	var diags diag.Diagnostics

	config := emptyModel()
	config.InstanceId = int64Set(t, 94, 95)
	config.Uuid = strSet(t, "a", "b")
	config.Description = strSet(t, "%prod%")
	config.PlanCode = strSet(t, "kvm-%")
	config.PlanName = strSet(t, "1 CPU%")
	config.ContainerId = int64Set(t, 135)
	config.InstanceCategory = strSet(t, "os", "web")
	config.Labels = strSet(t, "blue", "green")
	config.AllLabels = strSet(t, "web")

	p := buildServerSideParams(context.Background(), &config, &diags)

	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}

	if len(p.instanceIDs) != 2 || len(p.uuids) != 2 || len(p.instanceCategories) != 2 {
		t.Errorf("repeatable arguments not forwarded in full: %+v", p)
	}

	if len(p.descriptions) != 1 || p.descriptions[0] != "%prod%" {
		t.Errorf("description = %v, want [%%prod%%]", p.descriptions)
	}

	if len(p.planCodes) != 1 || len(p.planNames) != 1 || len(p.containerIDs) != 1 {
		t.Errorf("plan_code/plan_name/container_id not forwarded: %+v", p)
	}

	if len(p.labels) != 2 || len(p.allLabels) != 1 {
		t.Errorf("labels/all_labels not forwarded in full: %+v", p)
	}
}

// Every single-valued argument maps to its own parameter; a mismapped one
// would silently filter on the wrong thing.
func TestBuildServerSideParamsAllScalarArguments(t *testing.T) {
	t.Parallel()

	var diags diag.Diagnostics

	config := emptyModel()
	config.Phrase = types.StringValue("web")
	config.CloudId = types.Int64Value(3)
	config.GroupId = types.Int64Value(7)
	config.PlanId = types.Int64Value(11)
	config.ServerId = types.Int64Value(97)
	config.ParentServerId = types.Int64Value(36)
	config.InstanceType = types.StringValue("mvm")
	config.Status = types.StringValue("running")
	config.Environment = types.StringValue("dev")
	config.InstanceLevel = types.StringValue("user")
	config.IncludeSystem = types.BoolValue(true)
	config.CreatedById = types.Int64Value(63)
	config.AgentInstalled = types.BoolValue(true)
	config.ShowDeleted = types.BoolValue(true)
	config.Deleted = types.BoolValue(true)
	config.LastUpdated = types.StringValue("2026-01-31T00:00:00Z")
	config.ExpireDate = types.StringValue("2026-12-31")
	config.ExpireDateMin = types.StringValue("2026-01-01")
	config.ExpireDays = types.StringValue("30")
	config.ExpireDaysMin = types.StringValue("1")
	config.ShutdownDate = types.StringValue("2026-12-31")
	config.ShutdownDateMin = types.StringValue("2026-01-01")
	config.ShutdownDays = types.StringValue("30")
	config.ShutdownDaysMin = types.StringValue("1")
	config.IncludeTenants = types.BoolValue(true)
	config.TenantId = types.Int64Value(2)
	config.Sort = types.StringValue("lastUpdated")
	config.Direction = types.StringValue("desc")

	p := buildServerSideParams(context.Background(), &config, &diags)

	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}

	wantStr := map[string]struct {
		got  *string
		want string
	}{
		"phrase":            {p.phrase, "web"},
		"instance_type":     {p.instanceType, "mvm"},
		"status":            {p.status, "running"},
		"environment":       {p.environment, "dev"},
		"instance_level":    {p.instanceLevel, "user"},
		"expire_date":       {p.expireDate, "2026-12-31"},
		"expire_date_min":   {p.expireDateMin, "2026-01-01"},
		"expire_days":       {p.expireDays, "30"},
		"expire_days_min":   {p.expireDaysMin, "1"},
		"shutdown_date":     {p.shutdownDate, "2026-12-31"},
		"shutdown_date_min": {p.shutdownDateMin, "2026-01-01"},
		"shutdown_days":     {p.shutdownDays, "30"},
		"shutdown_days_min": {p.shutdownDaysMin, "1"},
		"sort":              {p.sort, "lastUpdated"},
		"direction":         {p.direction, "desc"},
	}

	for name, tc := range wantStr {
		if tc.got == nil || *tc.got != tc.want {
			t.Errorf("%s = %v, want %q", name, tc.got, tc.want)
		}
	}

	wantInt := map[string]struct {
		got  *int64
		want int64
	}{
		"cloud_id":         {p.cloudID, 3},
		"group_id":         {p.groupID, 7},
		"plan_id":          {p.planID, 11},
		"server_id":        {p.serverID, 97},
		"parent_server_id": {p.parentServerID, 36},
		"created_by_id":    {p.createdByID, 63},
		"tenant_id":        {p.tenantID, 2},
	}

	for name, tc := range wantInt {
		if tc.got == nil || *tc.got != tc.want {
			t.Errorf("%s = %v, want %d", name, tc.got, tc.want)
		}
	}

	for name, got := range map[string]*bool{
		"include_system":  p.includeSystem,
		"agent_installed": p.agentInstalled,
		"show_deleted":    p.showDeleted,
		"deleted":         p.deleted,
		"include_tenants": p.includeTenants,
	} {
		if got == nil || !*got {
			t.Errorf("%s = %v, want true", name, got)
		}
	}

	want := time.Date(2026, time.January, 31, 0, 0, 0, 0, time.UTC)
	if p.lastUpdated == nil || !p.lastUpdated.Equal(want) {
		t.Errorf("last_updated = %v, want %v", p.lastUpdated, want)
	}
}

// An unparseable last_updated is refused before anything is fetched. Forwarded
// as-is the server would ignore it, which would silently widen the result.
func TestBuildServerSideParamsRejectsBadLastUpdated(t *testing.T) {
	t.Parallel()

	var diags diag.Diagnostics

	config := emptyModel()
	config.LastUpdated = types.StringValue("yesterday")

	p := buildServerSideParams(context.Background(), &config, &diags)

	if !diags.HasError() {
		t.Fatal("expected a diagnostic for an unparseable last_updated")
	}

	if p.lastUpdated != nil {
		t.Errorf("last_updated = %v, want unset after a parse failure", p.lastUpdated)
	}
}

func TestStringsAndInt64sFromSet(t *testing.T) {
	t.Parallel()

	var diags diag.Diagnostics
	ctx := context.Background()

	if got := stringsFromSet(ctx, types.SetNull(types.StringType), &diags); got != nil {
		t.Errorf("null set = %v, want nil", got)
	}

	if got := int64sFromSet(ctx, types.SetUnknown(types.Int64Type), &diags); got != nil {
		t.Errorf("unknown set = %v, want nil", got)
	}

	if got := stringsFromSet(ctx, strSet(t, "a", "b"), &diags); len(got) != 2 {
		t.Errorf("strings = %v, want two", got)
	}

	if got := int64sFromSet(ctx, int64Set(t, 1, 2, 3), &diags); len(got) != 3 {
		t.Errorf("int64s = %v, want three", got)
	}

	if diags.HasError() {
		t.Errorf("unexpected diagnostics: %v", diags)
	}
}

// last_updated reaches the server in the one RFC 3339 shape its date parsing
// recognises, `2026-01-31T00:00:00Z`: an offset is converted to UTC and a
// fractional second dropped. Forwarded as given, either would leave the
// server with a length it does not know and no filter applied at all.
func TestBuildServerSideParamsNormalisesLastUpdated(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"2026-01-31T00:00:00Z":             "2026-01-31T00:00:00Z",
		"2026-01-31T01:00:00+01:00":        "2026-01-31T00:00:00Z",
		"2026-01-30T19:00:00-05:00":        "2026-01-31T00:00:00Z",
		"2026-01-31T00:00:00.5Z":           "2026-01-31T00:00:00Z",
		"2026-01-31T00:00:00.123456789Z":   "2026-01-31T00:00:00Z",
		"2026-01-31T01:00:00.999999+01:00": "2026-01-31T00:00:00Z",
	}

	for in, want := range cases {
		var diags diag.Diagnostics

		config := emptyModel()
		config.LastUpdated = types.StringValue(in)

		p := buildServerSideParams(context.Background(), &config, &diags)
		if diags.HasError() {
			t.Fatalf("%s: unexpected diagnostics: %v", in, diags)
		}

		if p.lastUpdated == nil {
			t.Fatalf("%s: last_updated not forwarded", in)
		}

		// RFC3339Nano is what the SDK sends; it must come out as the plain form.
		if got := p.lastUpdated.Format(time.RFC3339Nano); got != want {
			t.Errorf("%s: forwarded as %q, want %q", in, got, want)
		}
	}
}
