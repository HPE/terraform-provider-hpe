// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package serviceplan

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
)

// After an edit in the Morpheus UI the plan's config.ranges is an object of
// empty members ({"minMemory":"", "maxMemory":null, ...} -- seen on 9.1.0.2);
// a resource that configured no config_ranges must read that back as null,
// not as a block of nulls that fails the apply as an inconsistent result
// (MORPH-21044). A range with a value is still read back as a block.
func TestUnitConfigRangesAllEmptyReadsAsNull(t *testing.T) {
	t.Parallel()

	serve := func(ranges string) *sdk.APIClient { return servePlanWithConfig(t, `,"ranges":`+ranges) }

	ctx := context.Background()
	notConfigured := NewConfigRangesValueNull()

	state, found, diags := getServicePlanAsState(ctx, 7, serve(
		`{"minMemory":"","maxMemory":null,"minCores":"","maxCores":"","minStorage":"","maxStorage":""}`), notConfigured)
	if diags.HasError() || !found {
		t.Fatalf("read: found=%v diags=%v", found, diags)
	}

	if !state.ConfigRanges.IsNull() {
		t.Errorf("all-empty ranges: config_ranges = %v, want null", state.ConfigRanges)
	}

	state, found, diags = getServicePlanAsState(ctx, 7, serve(`{"minMemory":1073741824,"maxMemory":""}`), notConfigured)
	if diags.HasError() || !found {
		t.Fatalf("read: found=%v diags=%v", found, diags)
	}

	ranges := state.ConfigRanges
	if ranges.IsNull() || ranges.MinMemory.ValueInt64() != 1073741824 || !ranges.MaxMemory.IsNull() {
		t.Errorf("one range set: config_ranges = %v, want min_memory 1073741824 and max_memory null", state.ConfigRanges)
	}
}

// servePlanWithConfig serves one service plan whose config object carries the
// size types and whatever extra is appended (a leading comma included).
func servePlanWithConfig(t *testing.T, extra string) *sdk.APIClient {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"servicePlan":{"id":7,"name":"p","code":"p","active":true,"provisionType":{"id":1,"code":"kvm"},` +
			`"config":{"storageSizeType":"gb","memorySizeType":"gb"` + extra + `}}}`))
	}))
	t.Cleanup(srv.Close)

	cfg := sdk.NewConfiguration()
	cfg.Servers = sdk.ServerConfigurations{{URL: srv.URL}}

	return sdk.NewAPIClient(cfg)
}

// A configuration that sets config_ranges with every member null (an empty
// block, or members that all evaluate to null) plans an object of nulls. The
// read must give that object back whatever the appliance holds for a plan
// with no range (an all-empty object, an empty object, or no ranges at all):
// reading it as null would fail the apply with "was an object, but now null".
// A block the configuration never set still reads as null in each case.
func TestUnitConfiguredAllNullConfigRangesReadsAsBlock(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	nulls := map[string]attr.Value{}
	for name := range (ConfigRangesValue{}).AttributeTypes(ctx) {
		nulls[name] = types.Int64Null()
	}

	configured, diags := NewConfigRangesValue(ConfigRangesValue{}.AttributeTypes(ctx), nulls)
	if diags.HasError() {
		t.Fatal(diags)
	}

	for name, extra := range map[string]string{
		"all-empty ranges": `,"ranges":{"minMemory":"","maxMemory":null,"minCores":""}`,
		"empty ranges":     `,"ranges":{}`,
		"no ranges":        ``,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			state, found, diags := getServicePlanAsState(ctx, 7, servePlanWithConfig(t, extra), configured)
			if diags.HasError() || !found {
				t.Fatalf("read: found=%v diags=%v", found, diags)
			}

			if state.ConfigRanges.IsNull() || !state.ConfigRanges.Equal(configured) {
				t.Errorf("configured all-null block: config_ranges = %v, want the block of nulls", state.ConfigRanges)
			}

			state, found, diags = getServicePlanAsState(ctx, 7, servePlanWithConfig(t, extra), NewConfigRangesValueNull())
			if diags.HasError() || !found {
				t.Fatalf("read: found=%v diags=%v", found, diags)
			}

			if !state.ConfigRanges.IsNull() {
				t.Errorf("block not configured: config_ranges = %v, want null", state.ConfigRanges)
			}
		})
	}
}
