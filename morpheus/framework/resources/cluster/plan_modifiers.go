// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster

import (
	"context"
	"net/netip"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
)

// stateOnUpdate is the plan modifier of a computed attribute the resource
// reads but never changes, such as cpu_placement_mode: the plan of an update
// keeps the recorded value, a null one included, since the apply reads back
// what the refresh read. (UseStateForUnknown leaves a null recorded value
// unknown, which shows as "known after apply" on every update.)
func stateOnUpdate() planmodifier.String {
	return stateOnUpdateModifier{}
}

type stateOnUpdateModifier struct{}

func (stateOnUpdateModifier) Description(_ context.Context) string {
	return "An update keeps the recorded value."
}

func (m stateOnUpdateModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (stateOnUpdateModifier) PlanModifyString(
	_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse,
) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || !req.PlanValue.IsUnknown() || req.ConfigValue.IsUnknown() {
		return
	}
	resp.PlanValue = req.StateValue
}

// hostListDrift compares a computed host list read back after an apply with
// the one the plan promised (see hksWorkerHostsAllPlan, hvmHostsAllPlan),
// both given as the addresses they contain with the entry each address
// stands for. It returns the addresses that differ, split into those outside
// the configured membership and those within it. A difference only outside
// the configuration is a member that joined or left the cluster outside
// Terraform between the refresh and the apply, not the provider's doing:
// the caller records the planned list, with a warning, and the next refresh
// reports the change as usual. A difference within the configuration means
// the apply did not do what the plan said; the caller records what it read
// and Terraform reports the inconsistency.
func hostListDrift(planned, read map[netip.Addr]string, managed map[netip.Addr]bool) (outside, within []string) {
	differing := map[netip.Addr]string{}
	for address, entry := range planned {
		if other, ok := read[address]; !ok || other != entry {
			differing[address] = entry
		}
	}
	for address, entry := range read {
		if other, ok := planned[address]; !ok || other != entry {
			differing[address] = entry
		}
	}
	for address, entry := range differing {
		if managed[address] {
			within = append(within, entry)
		} else {
			outside = append(outside, entry)
		}
	}
	sort.Strings(outside)
	sort.Strings(within)

	return outside, within
}
