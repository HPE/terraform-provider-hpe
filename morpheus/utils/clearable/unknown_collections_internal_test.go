// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package clearable

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// The custom list, set and map types below are the minimum of what a generated
// attribute with a custom type has: a type whose values are its own value
// type. The plan refuses a base value for such an attribute, and reading one
// into a base value fails, which is what UnknownComputed has to get right when
// it re-runs their plan modifiers.

type customListType struct{ basetypes.ListType }

func (t customListType) Equal(o attr.Type) bool {
	other, ok := o.(customListType)

	return ok && t.ListType.Equal(other.ListType)
}

func (t customListType) String() string { return "customListType" }

func (t customListType) ValueFromList(_ context.Context, in basetypes.ListValue) (basetypes.ListValuable, diag.Diagnostics) {
	return customListValue{ListValue: in}, nil
}

func (t customListType) ValueFromTerraform(ctx context.Context, in tftypes.Value) (attr.Value, error) {
	v, err := t.ListType.ValueFromTerraform(ctx, in)
	if err != nil {
		return nil, err
	}

	list, ok := v.(basetypes.ListValue)
	if !ok {
		return nil, fmt.Errorf("unexpected %T from ListType.ValueFromTerraform", v)
	}

	return customListValue{ListValue: list}, nil
}

func (t customListType) ValueType(context.Context) attr.Value { return customListValue{} }

type customListValue struct{ basetypes.ListValue }

func (v customListValue) Type(context.Context) attr.Type {
	return customListType{ListType: types.ListType{ElemType: types.StringType}}
}

func (v customListValue) Equal(o attr.Value) bool {
	other, ok := o.(customListValue)

	return ok && v.ListValue.Equal(other.ListValue)
}

type customSetType struct{ basetypes.SetType }

func (t customSetType) Equal(o attr.Type) bool {
	other, ok := o.(customSetType)

	return ok && t.SetType.Equal(other.SetType)
}

func (t customSetType) String() string { return "customSetType" }

func (t customSetType) ValueFromSet(_ context.Context, in basetypes.SetValue) (basetypes.SetValuable, diag.Diagnostics) {
	return customSetValue{SetValue: in}, nil
}

func (t customSetType) ValueFromTerraform(ctx context.Context, in tftypes.Value) (attr.Value, error) {
	v, err := t.SetType.ValueFromTerraform(ctx, in)
	if err != nil {
		return nil, err
	}

	set, ok := v.(basetypes.SetValue)
	if !ok {
		return nil, fmt.Errorf("unexpected %T from SetType.ValueFromTerraform", v)
	}

	return customSetValue{SetValue: set}, nil
}

func (t customSetType) ValueType(context.Context) attr.Value { return customSetValue{} }

type customSetValue struct{ basetypes.SetValue }

func (v customSetValue) Type(context.Context) attr.Type {
	return customSetType{SetType: types.SetType{ElemType: types.StringType}}
}

func (v customSetValue) Equal(o attr.Value) bool {
	other, ok := o.(customSetValue)

	return ok && v.SetValue.Equal(other.SetValue)
}

type customMapType struct{ basetypes.MapType }

func (t customMapType) Equal(o attr.Type) bool {
	other, ok := o.(customMapType)

	return ok && t.MapType.Equal(other.MapType)
}

func (t customMapType) String() string { return "customMapType" }

func (t customMapType) ValueFromMap(_ context.Context, in basetypes.MapValue) (basetypes.MapValuable, diag.Diagnostics) {
	return customMapValue{MapValue: in}, nil
}

func (t customMapType) ValueFromTerraform(ctx context.Context, in tftypes.Value) (attr.Value, error) {
	v, err := t.MapType.ValueFromTerraform(ctx, in)
	if err != nil {
		return nil, err
	}

	m, ok := v.(basetypes.MapValue)
	if !ok {
		return nil, fmt.Errorf("unexpected %T from MapType.ValueFromTerraform", v)
	}

	return customMapValue{MapValue: m}, nil
}

func (t customMapType) ValueType(context.Context) attr.Value { return customMapValue{} }

type customMapValue struct{ basetypes.MapValue }

func (v customMapValue) Type(context.Context) attr.Type {
	return customMapType{MapType: types.MapType{ElemType: types.StringType}}
}

func (v customMapValue) Equal(o attr.Value) bool {
	other, ok := o.(customMapValue)

	return ok && v.MapValue.Equal(other.MapValue)
}

// collectionSchema has, for each of list, set and map, a computed attribute
// kept by UseStateForUnknown with a custom type, the same with the base type,
// and a computed one with no plan modifier.
func collectionSchema() schema.Schema {
	return schema.Schema{
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{Required: true},

			"custom_list": schema.ListAttribute{
				ElementType: types.StringType, Optional: true, Computed: true,
				CustomType:    customListType{ListType: types.ListType{ElemType: types.StringType}},
				PlanModifiers: []planmodifier.List{listplanmodifier.UseStateForUnknown()},
			},
			"base_list": schema.ListAttribute{
				ElementType: types.StringType, Optional: true, Computed: true,
				PlanModifiers: []planmodifier.List{listplanmodifier.UseStateForUnknown()},
			},
			"volatile_list": schema.ListAttribute{ElementType: types.StringType, Computed: true},

			"custom_set": schema.SetAttribute{
				ElementType: types.StringType, Optional: true, Computed: true,
				CustomType:    customSetType{SetType: types.SetType{ElemType: types.StringType}},
				PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()},
			},
			"base_set": schema.SetAttribute{
				ElementType: types.StringType, Optional: true, Computed: true,
				PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()},
			},
			"volatile_set": schema.SetAttribute{ElementType: types.StringType, Computed: true},

			"custom_map": schema.MapAttribute{
				ElementType: types.StringType, Optional: true, Computed: true,
				CustomType:    customMapType{MapType: types.MapType{ElemType: types.StringType}},
				PlanModifiers: []planmodifier.Map{mapplanmodifier.UseStateForUnknown()},
			},
			"base_map": schema.MapAttribute{
				ElementType: types.StringType, Optional: true, Computed: true,
				PlanModifiers: []planmodifier.Map{mapplanmodifier.UseStateForUnknown()},
			},
			"volatile_map": schema.MapAttribute{ElementType: types.StringType, Computed: true},
		},
	}
}

// collectionRequest is a ModifyPlan request over collectionSchema where every
// collection has a value in state and the configuration sets only the name:
// the proposed plan is the prior state.
func collectionRequest(ctx context.Context, t *testing.T) (resource.ModifyPlanRequest, *resource.ModifyPlanResponse) {
	t.Helper()

	sch := collectionSchema()

	list := func(vs ...string) tftypes.Value {
		elems := make([]tftypes.Value, 0, len(vs))
		for _, v := range vs {
			elems = append(elems, str(v))
		}

		return tftypes.NewValue(tftypes.List{ElementType: tftypes.String}, elems)
	}

	set := func(vs ...string) tftypes.Value { return strSet(vs...) }

	mapOf := func(k, v string) tftypes.Value {
		return tftypes.NewValue(tftypes.Map{ElementType: tftypes.String}, map[string]tftypes.Value{k: str(v)})
	}

	state := tfsdk.State{Schema: sch, Raw: object(ctx, t, sch, map[string]tftypes.Value{
		"name":          str("n"),
		"custom_list":   list("a", "b"),
		"base_list":     list("c"),
		"volatile_list": list("d"),
		"custom_set":    set("e", "f"),
		"base_set":      set("g"),
		"volatile_set":  set("h"),
		"custom_map":    mapOf("k1", "v1"),
		"base_map":      mapOf("k2", "v2"),
		"volatile_map":  mapOf("k3", "v3"),
	})}

	req := resource.ModifyPlanRequest{
		Config: tfsdk.Config{Schema: sch, Raw: object(ctx, t, sch, map[string]tftypes.Value{"name": str("n")})},
		State:  state,
		Plan:   tfsdk.Plan(state),
	}

	return req, &resource.ModifyPlanResponse{Plan: req.Plan}
}

// isA reports whether a value has the Go type T.
func isA[T attr.Value](v attr.Value) bool {
	_, ok := v.(T)

	return ok
}

// UnknownComputed marks a computed collection the configuration does not set
// as unknown and then re-runs its plan modifiers. For a list, a set and a map
// alike: one kept by UseStateForUnknown gets its prior value back, whether its
// type is the base type or a custom one, and the value written to the plan has
// the attribute's own type; one with no modifier stays unknown. The custom
// types are the case that failed before the helper read values generically:
// the framework refuses a base value for an attribute with a custom type.
func TestUnknownComputedHandlesListsSetsAndMaps(t *testing.T) {
	ctx := context.Background()
	req, resp := collectionRequest(ctx, t)

	mustNoDiags(t, UnknownComputed(ctx, req, resp))

	// Kept by UseStateForUnknown: the prior value, in the attribute's type.
	for name, check := range map[string]func(attr.Value) bool{
		"custom_list": isA[customListValue],
		"base_list":   isA[basetypes.ListValue],
		"custom_set":  isA[customSetValue],
		"base_set":    isA[basetypes.SetValue],
		"custom_map":  isA[customMapValue],
		"base_map":    isA[basetypes.MapValue],
	} {
		got := planValue(ctx, t, resp.Plan, path.Root(name))
		if got.IsUnknown() || got.IsNull() {
			t.Errorf("%s = %v, want the prior value kept by UseStateForUnknown", name, got)

			continue
		}

		if !check(got) {
			t.Errorf("%s was written to the plan as %T, not as the attribute's own value type", name, got)
		}

		want := planValue(ctx, t, tfsdk.Plan(req.State), path.Root(name))
		if !got.Equal(want) {
			t.Errorf("%s = %v, want the prior %v", name, got, want)
		}
	}

	// No plan modifier: unknown, as the framework would leave it.
	for _, name := range []string{"volatile_list", "volatile_set", "volatile_map"} {
		if v := planValue(ctx, t, resp.Plan, path.Root(name)); !v.IsUnknown() {
			t.Errorf("%s = %v, want unknown", name, v)
		}
	}

	// A second run changes nothing.
	once := resp.Plan.Raw
	req.Plan = resp.Plan

	mustNoDiags(t, UnknownComputed(ctx, req, resp))

	if !resp.Plan.Raw.Equal(once) {
		t.Errorf("second run changed the plan:\n%s\n%s", once, resp.Plan.Raw)
	}
}
