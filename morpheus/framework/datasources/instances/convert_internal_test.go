// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package instances

import (
	"context"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
)

// A bare instance converts without error: every absent field is null, every
// absent nested object a null object rather than one full of nulls, and the
// element is a known value the set will accept.
func TestInstanceToValueOnMinimalInstance(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	inst := sdk.ListInstances200ResponseAllOfInstancesInner{Id: new(int64(1))}

	v, diags := instanceToValue(ctx, &inst)
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}

	if v.IsNull() || v.IsUnknown() {
		t.Fatal("element is not a known value")
	}

	if v.Id.ValueInt64() != 1 {
		t.Errorf("id = %d, want 1", v.Id.ValueInt64())
	}

	for name, val := range map[string]attr.Value{
		"name":        v.Name,
		"description": v.Description,
		"status":      v.Status,
		"date_created": v.
			DateCreated,
		"tenant_id":       v.TenantId,
		"hourly_cost":     v.HourlyCost,
		"labels":          v.Labels,
		"tags":            v.Tags,
		"servers":         v.Servers,
		"containers":      v.Containers,
		"connection_info": v.ConnectionInfo,
		"cloud":           v.Cloud,
		"cluster":         v.Cluster,
		"group":           v.Group,
		"tenant":          v.Tenant,
		"plan":            v.Plan,
		"layout":          v.Layout,
		"instance_type":   v.InstanceType,
		"created_by":      v.CreatedBy,
		"owner":           v.Owner,
	} {
		if !val.IsNull() {
			t.Errorf("%s = %v on a bare instance, want null", name, val)
		}
	}

	// The element must be accepted by the set it is collected into.
	if _, d := v.ToObjectValue(ctx); d.HasError() {
		t.Errorf("element does not render as an object: %v", d)
	}
}

// Every field maps to its own attribute, including the nested objects, the
// nullable wrappers and the timestamp.
func TestInstanceToValueMapsFields(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	created := time.Date(2026, time.March, 4, 5, 6, 7, 0, time.UTC)

	inst := fixtureInstance()
	inst.DateCreated = &created
	inst.Labels = []string{"blue", "green"}
	inst.Servers = []int64{10, 11}
	inst.Containers = []int64{20}
	inst.MaxMemory = new(int64(1073741824))
	inst.MaxCpu = *sdk.NewNullableInt64(new(int64(2)))
	inst.HourlyCost = new(float32(0.25))
	inst.Locked = new(true)
	inst.Notes = *sdk.NewNullableString(new("keep"))
	inst.Tags = []sdk.ListInstances200ResponseAllOfInstancesInnerTagsInner{
		{Name: new("team"), Value: *sdk.NewNullableString(new("web"))},
	}
	inst.ConnectionInfo = []sdk.ListInstances200ResponseAllOfInstancesInnerConnectionInfoInner{
		{Ip: new("10.0.0.5"), Port: *sdk.NewNullableInt64(new(int64(22))), Name: new("ssh")},
	}
	inst.Cluster.Type = *sdk.NewNullableListInstances200ResponseAllOfInstancesInnerClusterType(
		&sdk.ListInstances200ResponseAllOfInstancesInnerClusterType{
			Id: new(int64(9)), Code: new("kvm-cluster"), Name: new("HVM Cluster"),
		})
	inst.Owner = &sdk.ListInstances200ResponseAllOfInstancesInnerOwner{
		Id: new(int64(63)), Username: new("admin"),
	}

	v, diags := instanceToValue(ctx, &inst)
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}

	strs := map[string]struct {
		got  string
		want string
	}{
		"name":         {v.Name.ValueString(), "web-01"},
		"display_name": {v.DisplayName.ValueString(), "Web 01"},
		"description":  {v.Description.ValueString(), "front end"},
		"status":       {v.Status.ValueString(), "running"},
		"environment":  {v.Environment.ValueString(), "production"},
		"host_name":    {v.HostName.ValueString(), "web-01.example.com"},
		"uuid":         {v.Uuid.ValueString(), "1c7b9c3e-0f7a-4c5c-9a3e-2b1d0f6e8a11"},
		"notes":        {v.Notes.ValueString(), "keep"},
		"date_created": {v.DateCreated.ValueString(), "2026-03-04T05:06:07Z"},
	}

	for name, tc := range strs {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", name, tc.got, tc.want)
		}
	}

	ints := map[string]struct {
		got  int64
		want int64
	}{
		"id":         {v.Id.ValueInt64(), 94},
		"tenant_id":  {v.TenantId.ValueInt64(), 1},
		"max_memory": {v.MaxMemory.ValueInt64(), 1073741824},
		"max_cpu":    {v.MaxCpu.ValueInt64(), 2},
	}

	for name, tc := range ints {
		if tc.got != tc.want {
			t.Errorf("%s = %d, want %d", name, tc.got, tc.want)
		}
	}

	if !v.Locked.ValueBool() {
		t.Error("locked = false, want true")
	}

	if cost, _ := v.HourlyCost.ValueBigFloat().Float32(); cost != 0.25 {
		t.Errorf("hourly_cost = %v, want 0.25", cost)
	}

	if n := len(v.Labels.Elements()); n != 2 {
		t.Errorf("labels has %d elements, want 2", n)
	}

	if n := len(v.Servers.Elements()); n != 2 {
		t.Errorf("servers has %d elements, want 2", n)
	}

	if n := len(v.Containers.Elements()); n != 1 {
		t.Errorf("containers has %d elements, want 1", n)
	}

	if n := len(v.Tags.Elements()); n != 1 {
		t.Errorf("tags has %d elements, want 1", n)
	}

	if n := len(v.ConnectionInfo.Elements()); n != 1 {
		t.Errorf("connection_info has %d elements, want 1", n)
	}

	// Nested objects carry their fields under the singular's names.
	objs := map[string]struct {
		got  attr.Value
		attr string
		want string
	}{
		"cloud.type":          {v.Cloud, "type", "mvm"},
		"cloud.name":          {v.Cloud, "name", "hvm"},
		"group.name":          {v.Group, "name", "Production"},
		"tenant.name":         {v.Tenant, "name", "Master"},
		"plan.code":           {v.Plan, "code", "kvm-vm-1024"},
		"layout.name":         {v.Layout, "name", "Single HVM"},
		"instance_type.code":  {v.InstanceType, "code", "mvm"},
		"created_by.username": {v.CreatedBy, "username", "admin"},
		"owner.username":      {v.Owner, "username", "admin"},
		"cluster.name":        {v.Cluster, "name", "Duck"},
	}

	for name, tc := range objs {
		got := objectAttr(t, tc.got, tc.attr)
		if got != tc.want {
			t.Errorf("%s = %q, want %q", name, got, tc.want)
		}
	}

	// The cluster's type is itself a nested object, under cluster_type.
	if got := objectAttr(t, v.Cluster.Attributes()["cluster_type"], "code"); got != "kvm-cluster" {
		t.Errorf("cluster.cluster_type.code = %q, want %q", got, "kvm-cluster")
	}
}

// objectAttr reads a string attribute out of an object value, failing the test
// when the value is not an object or lacks the attribute.
func objectAttr(t *testing.T, v attr.Value, name string) string {
	t.Helper()

	obj, ok := v.(interface {
		Attributes() map[string]attr.Value
	})
	if !ok {
		t.Fatalf("%v is not an object value", v)
	}

	a, ok := obj.Attributes()[name]
	if !ok {
		t.Fatalf("object has no attribute %q", name)
	}

	s, ok := a.(interface{ ValueString() string })
	if !ok {
		t.Fatalf("attribute %q is not a string", name)
	}

	return s.ValueString()
}
