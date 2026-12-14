// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package instances

import (
	"context"
	"fmt"
	"regexp"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
)

// compiledFilter is a filter block with its values pre-compiled as regular
// expressions.
type compiledFilter struct {
	field string
	res   []*regexp.Regexp
}

func compileFilters(
	ctx context.Context,
	filterSet types.Set,
	diags *diag.Diagnostics,
) []compiledFilter {
	if filterSet.IsNull() || filterSet.IsUnknown() {
		return nil
	}

	var filterBlocks []FilterValue

	diags.Append(filterSet.ElementsAs(ctx, &filterBlocks, false)...)

	if diags.HasError() {
		return nil
	}

	compiled := make([]compiledFilter, 0, len(filterBlocks))

	for _, b := range filterBlocks {
		field := b.Name.ValueString()

		var values []string

		diags.Append(b.Values.ElementsAs(ctx, &values, false)...)

		if diags.HasError() {
			return nil
		}

		res := make([]*regexp.Regexp, 0, len(values))

		for _, v := range values {
			re, err := regexp.Compile(v)
			if err != nil {
				diags.AddError(summary, fmt.Sprintf(
					"invalid regular expression %q for filter %q: %s", v, field, err))

				return nil
			}

			res = append(res, re)
		}

		compiled = append(compiled, compiledFilter{field: field, res: res})
	}

	return compiled
}

// phraseFromFilters derives a server-side phrase from a name filter block,
// where one can be derived soundly.
//
// A filter block is evaluated here, after everything matching the server-side
// arguments has been fetched, so a configuration filtering only by block reads
// every instance. Where the block's expression begins with a literal, that
// literal must appear in every name it can match, and the API can be asked to
// return only names containing it.
//
// This is sound in one direction only, which is the direction that matters.
// phrase is ilike('name', '%phrase%'), a case-insensitive substring; a regular
// expression's literal prefix is case-sensitive. The server therefore returns a
// superset of what the block will accept, and the block still runs afterwards.
// Narrowing further server-side would risk discarding a row the block would
// have matched.
//
// Only a single-valued block on name qualifies. The server's phrase matches
// the instance's name, not its display name, so a display_name block offers
// nothing sound to narrow on. Values within a block are ORed, and one phrase
// cannot express that union unless the values share a prefix — not worth the
// subtlety for the gain.
func phraseFromFilters(filters []compiledFilter) (string, bool) {
	for _, f := range filters {
		if f.field != "name" || len(f.res) != 1 {
			continue
		}

		// LiteralPrefix reports a string every match must begin with. Whether
		// it is the complete match does not matter: a prefix is contained in
		// the match either way, which is all a substring search needs.
		prefix, _ := f.res[0].LiteralPrefix()
		if prefix != "" {
			return prefix, true
		}
	}

	return "", false
}

// selectInstances de-duplicates the fetched instances by id and keeps those
// the filter blocks accept, preserving the order the endpoint served them.
//
// De-duplication is needed because offset paging over a non-unique sort key
// can serve the same record twice: the API orders by name, names are not
// unique across groups and clouds, and rows can move between pages as ties
// are broken differently from one query to the next.
//
// An instance with no id cannot be de-duplicated and is kept as it comes.
// That should not happen — every instance the API returns has one — but
// dropping records on a missing field would be a worse failure than passing a
// duplicate through.
func selectInstances(
	instances []sdk.ListInstances200ResponseAllOfInstancesInner,
	filters []compiledFilter,
) []*sdk.ListInstances200ResponseAllOfInstancesInner {
	out := make([]*sdk.ListInstances200ResponseAllOfInstancesInner, 0, len(instances))
	seen := make(map[int64]struct{}, len(instances))

	for i := range instances {
		inst := &instances[i]

		if inst.Id != nil {
			if _, dup := seen[*inst.Id]; dup {
				continue
			}

			seen[*inst.Id] = struct{}{}
		}

		if !matchesFilters(inst, filters) {
			continue
		}

		out = append(out, inst)
	}

	return out
}

// matchesFilters reports whether an instance satisfies every filter block.
// Within a block any value may match; across blocks all must.
func matchesFilters(
	inst *sdk.ListInstances200ResponseAllOfInstancesInner,
	filters []compiledFilter,
) bool {
	for _, f := range filters {
		val, ok := fieldValue(inst, f.field)
		if !ok {
			return false
		}

		matched := false

		for _, re := range f.res {
			if re.MatchString(val) {
				matched = true

				break
			}
		}

		if !matched {
			return false
		}
	}

	return true
}

// fieldValue resolves a filter field name to the instance's value for it. The
// second result is false when the instance has no value, which cannot match
// any expression. Numeric ids are matched on their decimal form.
func fieldValue(
	inst *sdk.ListInstances200ResponseAllOfInstancesInner,
	field string,
) (string, bool) {
	switch field {
	case "name":
		return strValue(inst.Name)
	case "display_name":
		return strValue(inst.DisplayName)
	case "description":
		return strValue(inst.Description.Get())
	case "status":
		return strValue(inst.Status)
	case "environment":
		return strValue(inst.Environment.Get())
	case "host_name":
		return strValue(inst.HostName)
	case "uuid":
		return strValue(inst.Uuid)
	case "instance_type_code":
		if inst.InstanceType == nil {
			return "", false
		}

		return strValue(inst.InstanceType.Code)
	case "instance_type_name":
		if inst.InstanceType == nil {
			return "", false
		}

		return strValue(inst.InstanceType.Name)
	case "layout_name":
		if inst.Layout == nil {
			return "", false
		}

		return strValue(inst.Layout.Name)
	case "plan_code":
		if plan := inst.Plan.Get(); plan != nil {
			return strValue(plan.Code)
		}

		return "", false
	case "plan_name":
		if plan := inst.Plan.Get(); plan != nil {
			return strValue(plan.Name)
		}

		return "", false
	case "cloud_id":
		if inst.Cloud == nil {
			return "", false
		}

		return int64Value(inst.Cloud.Id)
	case "cloud_name":
		if inst.Cloud == nil {
			return "", false
		}

		return strValue(inst.Cloud.Name)
	case "group_id":
		if group := inst.Group.Get(); group != nil {
			return int64Value(group.Id)
		}

		return "", false
	case "group_name":
		if group := inst.Group.Get(); group != nil {
			return strValue(group.Name)
		}

		return "", false
	case "cluster_name":
		if inst.Cluster == nil {
			return "", false
		}

		return strValue(inst.Cluster.Name)
	case "tenant_id":
		return int64Value(tenantID(inst))
	case "created_by_username":
		if inst.CreatedBy == nil {
			return "", false
		}

		return strValue(inst.CreatedBy.Username)
	default:
		// Unreachable: the schema restricts the field name to the cases above.
		return "", false
	}
}

func strValue(s *string) (string, bool) {
	if s == nil {
		return "", false
	}

	return *s, true
}

func int64Value(i *int64) (string, bool) {
	if i == nil {
		return "", false
	}

	return strconv.FormatInt(*i, 10), true
}

// tenantID is the instance's owning tenant. The API reports it twice — as
// accountId and as tenant.id — and the two are the same tenant; the nested
// object is preferred because it is what the element exposes as tenant, and
// accountId covers an instance the API returns without the nested object.
func tenantID(inst *sdk.ListInstances200ResponseAllOfInstancesInner) *int64 {
	if tenant := inst.Tenant.Get(); tenant != nil && tenant.Id != nil {
		return tenant.Id
	}

	return inst.AccountId
}
