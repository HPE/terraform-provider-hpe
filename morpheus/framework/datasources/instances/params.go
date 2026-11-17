// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package instances

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
)

// serverSideParams is the set of query parameters a configuration maps to.
//
// It is computed separately from being applied so the mapping can be asserted
// directly: the generated request builder keeps its fields unexported, so a
// request that has been built cannot be inspected.
type serverSideParams struct {
	// Repeatable filters. The API matches an instance if any value matches.
	instanceIDs        []int64
	uuids              []string
	descriptions       []string
	planCodes          []string
	planNames          []string
	containerIDs       []int64
	instanceCategories []string
	labels             []string
	allLabels          []string

	// Single-valued filters.
	phrase         *string
	cloudID        *int64
	groupID        *int64
	planID         *int64
	serverID       *int64
	parentServerID *int64
	instanceType   *string
	status         *string
	environment    *string
	instanceLevel  *string
	includeSystem  *bool
	createdByID    *int64
	agentInstalled *bool
	showDeleted    *bool
	deleted        *bool
	lastUpdated    *time.Time

	// Expiry and shutdown ranges. The API takes these as strings.
	expireDate      *string
	expireDateMin   *string
	expireDays      *string
	expireDaysMin   *string
	shutdownDate    *string
	shutdownDateMin *string
	shutdownDays    *string
	shutdownDaysMin *string

	includeTenants *bool
	tenantID       *int64

	sort      *string
	direction *string
}

// buildServerSideParams maps the configured arguments onto query parameters.
//
// Only structured values are included. A filter block's regular expression must
// never reach the server: matching there is a SQL `like`, so forwarding
// `^web.*$` would search for that literal and match nothing.
func buildServerSideParams(
	ctx context.Context,
	config *InstancesModel,
	diags *diag.Diagnostics,
) serverSideParams {
	p := serverSideParams{
		instanceIDs:        int64sFromSet(ctx, config.InstanceId, diags),
		uuids:              stringsFromSet(ctx, config.Uuid, diags),
		descriptions:       stringsFromSet(ctx, config.Description, diags),
		planCodes:          stringsFromSet(ctx, config.PlanCode, diags),
		planNames:          stringsFromSet(ctx, config.PlanName, diags),
		containerIDs:       int64sFromSet(ctx, config.ContainerId, diags),
		instanceCategories: stringsFromSet(ctx, config.InstanceCategory, diags),
		labels:             stringsFromSet(ctx, config.Labels, diags),
		allLabels:          stringsFromSet(ctx, config.AllLabels, diags),

		phrase:         optString(config.Phrase),
		cloudID:        optInt64(config.CloudId),
		groupID:        optInt64(config.GroupId),
		planID:         optInt64(config.PlanId),
		serverID:       optInt64(config.ServerId),
		parentServerID: optInt64(config.ParentServerId),
		instanceType:   optString(config.InstanceType),
		status:         optString(config.Status),
		environment:    optString(config.Environment),
		instanceLevel:  optString(config.InstanceLevel),
		includeSystem:  optBool(config.IncludeSystem),
		createdByID:    optInt64(config.CreatedById),
		agentInstalled: optBool(config.AgentInstalled),
		showDeleted:    optBool(config.ShowDeleted),
		deleted:        optBool(config.Deleted),

		expireDate:      optString(config.ExpireDate),
		expireDateMin:   optString(config.ExpireDateMin),
		expireDays:      optString(config.ExpireDays),
		expireDaysMin:   optString(config.ExpireDaysMin),
		shutdownDate:    optString(config.ShutdownDate),
		shutdownDateMin: optString(config.ShutdownDateMin),
		shutdownDays:    optString(config.ShutdownDays),
		shutdownDaysMin: optString(config.ShutdownDaysMin),

		includeTenants: optBool(config.IncludeTenants),
		tenantID:       optInt64(config.TenantId),

		sort:      optString(config.Sort),
		direction: optString(config.Direction),
	}

	// The SDK sends last_updated as a timestamp, so the configured string has
	// to parse. Fail here, before anything is fetched, rather than let the
	// server interpret an unparseable date as "no filter".
	//
	// The server's date parsing dispatches on the string's length and knows
	// only a few shapes, among them `2026-01-31T00:00:00Z`; an offset such as
	// `+01:00` or a fractional second produces a length it does not know, and
	// it then silently applies no filter at all. The SDK formats the time with
	// RFC3339Nano as given, so normalise to UTC and whole seconds here.
	if s := optString(config.LastUpdated); s != nil {
		t, err := time.Parse(time.RFC3339, *s)
		if err != nil {
			diags.AddError(summary, fmt.Sprintf(
				"invalid last_updated %q: must be an RFC 3339 timestamp such as "+
					"2026-01-31T00:00:00Z: %s", *s, err))

			return p
		}

		t = t.UTC().Truncate(time.Second)
		p.lastUpdated = &t
	}

	return p
}

// apply sets the parameters on a request.
func (p serverSideParams) apply(
	apiReq sdk.ApiListInstancesRequest,
) sdk.ApiListInstancesRequest {
	if len(p.instanceIDs) > 0 {
		apiReq = apiReq.Id(p.instanceIDs)
	}

	if len(p.uuids) > 0 {
		apiReq = apiReq.Uuid(p.uuids)
	}

	if len(p.descriptions) > 0 {
		apiReq = apiReq.Description(p.descriptions)
	}

	if len(p.planCodes) > 0 {
		apiReq = apiReq.PlanCode(p.planCodes)
	}

	if len(p.planNames) > 0 {
		apiReq = apiReq.Plan(p.planNames)
	}

	if len(p.containerIDs) > 0 {
		apiReq = apiReq.ContainerId(p.containerIDs)
	}

	if len(p.instanceCategories) > 0 {
		apiReq = apiReq.InstanceCategory(p.instanceCategories)
	}

	if p.phrase != nil {
		apiReq = apiReq.Phrase(*p.phrase)
	}

	if p.cloudID != nil {
		apiReq = apiReq.ZoneId(*p.cloudID)
	}

	if p.groupID != nil {
		apiReq = apiReq.SiteId(*p.groupID)
	}

	if p.planID != nil {
		apiReq = apiReq.PlanId(*p.planID)
	}

	if p.serverID != nil {
		apiReq = apiReq.ServerId(*p.serverID)
	}

	if p.parentServerID != nil {
		apiReq = apiReq.ParentServerId(*p.parentServerID)
	}

	if p.instanceType != nil {
		apiReq = apiReq.InstanceType(*p.instanceType)
	}

	if p.status != nil {
		apiReq = apiReq.Status(*p.status)
	}

	if p.environment != nil {
		apiReq = apiReq.Environment(*p.environment)
	}

	if p.instanceLevel != nil {
		apiReq = apiReq.InstanceLevel(*p.instanceLevel)
	}

	if p.includeSystem != nil {
		apiReq = apiReq.IncludeSystem(*p.includeSystem)
	}

	if p.createdByID != nil {
		apiReq = apiReq.CreatedBy(*p.createdByID)
	}

	if p.agentInstalled != nil {
		apiReq = apiReq.AgentInstalled(*p.agentInstalled)
	}

	if p.showDeleted != nil {
		apiReq = apiReq.ShowDeleted(*p.showDeleted)
	}

	if p.deleted != nil {
		apiReq = apiReq.Deleted(*p.deleted)
	}

	if p.lastUpdated != nil {
		apiReq = apiReq.LastUpdated(*p.lastUpdated)
	}

	if p.expireDate != nil {
		apiReq = apiReq.ExpireDate(*p.expireDate)
	}

	if p.expireDateMin != nil {
		apiReq = apiReq.ExpireDateMin(*p.expireDateMin)
	}

	if p.expireDays != nil {
		apiReq = apiReq.ExpireDays(*p.expireDays)
	}

	if p.expireDaysMin != nil {
		apiReq = apiReq.ExpireDaysMin(*p.expireDaysMin)
	}

	if p.shutdownDate != nil {
		apiReq = apiReq.ShutdownDate(*p.shutdownDate)
	}

	if p.shutdownDateMin != nil {
		apiReq = apiReq.ShutdownDateMin(*p.shutdownDateMin)
	}

	if p.shutdownDays != nil {
		apiReq = apiReq.ShutdownDays(*p.shutdownDays)
	}

	if p.shutdownDaysMin != nil {
		apiReq = apiReq.ShutdownDaysMin(*p.shutdownDaysMin)
	}

	if len(p.labels) > 0 {
		apiReq = apiReq.Labels(p.labels)
	}

	if len(p.allLabels) > 0 {
		apiReq = apiReq.AllLabels(p.allLabels)
	}

	if p.includeTenants != nil {
		apiReq = apiReq.IncludeTenants(*p.includeTenants)
	}

	if p.tenantID != nil {
		apiReq = apiReq.TenantId(*p.tenantID)
	}

	if p.sort != nil {
		apiReq = apiReq.Sort(*p.sort)
	}

	if p.direction != nil {
		apiReq = apiReq.Direction(*p.direction)
	}

	return apiReq
}

// optString returns the configured value, or nil when the argument is unset.
// A set value is forwarded whatever it is: an empty string is a value the user
// chose, not an absence.
func optString(v types.String) *string {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}

	return v.ValueStringPointer()
}

// optInt64 returns the configured value, or nil when the argument is unset.
func optInt64(v types.Int64) *int64 {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}

	return v.ValueInt64Pointer()
}

// optBool returns the configured value, or nil when the argument is unset.
// false is forwarded: it selects the opposite of true, which is a different
// query from not filtering at all.
func optBool(v types.Bool) *bool {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}

	return v.ValueBoolPointer()
}

func stringsFromSet(
	ctx context.Context,
	set types.Set,
	diags *diag.Diagnostics,
) []string {
	if set.IsNull() || set.IsUnknown() {
		return nil
	}

	var out []string
	diags.Append(set.ElementsAs(ctx, &out, false)...)

	return out
}

func int64sFromSet(
	ctx context.Context,
	set types.Set,
	diags *diag.Diagnostics,
) []int64 {
	if set.IsNull() || set.IsUnknown() {
		return nil
	}

	var out []int64
	diags.Append(set.ElementsAs(ctx, &out, false)...)

	return out
}
