// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package group

import (
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/types"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/clearable"
)

// The group's integration settings travel in the API's config object as
// strings (the ids as decimal strings, "" when unset), which the appliance
// stores as given. The resource exposes them as integer ids; an attribute
// removed from the configuration is cleared with "".

// integrationSettingsForCreate returns the config object for a create, or nil
// when no integration setting is configured.
func integrationSettingsForCreate(plan GroupModel) *sdk.AddGroupsRequestGroupConfig {
	cfg := &sdk.AddGroupsRequestGroupConfig{}
	any := false

	set := func(target **string, v types.Int64) {
		if !v.IsNull() && !v.IsUnknown() {
			*target = sdk.PtrString(strconv.FormatInt(v.ValueInt64(), 10))
			any = true
		}
	}

	set(&cfg.DnsIntegrationId, plan.DnsIntegrationId)
	set(&cfg.ConfigCmdbId, plan.CmdbIntegrationId)
	set(&cfg.ConfigCmId, plan.ChangeManagementIntegrationId)
	set(&cfg.ServiceRegistryId, plan.ServiceRegistryIntegrationId)
	set(&cfg.ConfigManagementId, plan.ConfigManagementIntegrationId)

	if !plan.CmdbDiscovery.IsNull() && !plan.CmdbDiscovery.IsUnknown() {
		cfg.ConfigCmdbDiscovery = plan.CmdbDiscovery.ValueBoolPointer()
		any = true
	}

	if !any {
		return nil
	}

	return cfg
}

// integrationSettingsForUpdate returns the config object for an update, or
// nil when none of the integration settings changes.
//
// The appliance replaces the group's whole config with the object it is sent,
// so the object is sent only when one of the settings actually changes -- an
// update of the name alone carries no config and leaves it as it is -- and,
// when it is sent, it carries all of them: each id when known, "" when being
// cleared, and the discovery flag when known.
func integrationSettingsForUpdate(plan, state GroupModel, pending clearable.Pending) *sdk.UpdateGroupsRequestGroupConfig {
	if !integrationSettingsChanged(plan, state, pending) {
		return nil
	}

	cfg := &sdk.UpdateGroupsRequestGroupConfig{}
	any := false

	set := func(target **string, name string, v types.Int64) {
		switch {
		case pending.Clears(name):
			*target = sdk.PtrString("")
			any = true
		case !v.IsNull() && !v.IsUnknown():
			*target = sdk.PtrString(strconv.FormatInt(v.ValueInt64(), 10))
			any = true
		}
	}

	set(&cfg.DnsIntegrationId, "dns_integration_id", plan.DnsIntegrationId)
	set(&cfg.ConfigCmdbId, "cmdb_integration_id", plan.CmdbIntegrationId)
	set(&cfg.ConfigCmId, "change_management_integration_id", plan.ChangeManagementIntegrationId)
	set(&cfg.ServiceRegistryId, "service_registry_integration_id", plan.ServiceRegistryIntegrationId)
	set(&cfg.ConfigManagementId, "config_management_integration_id", plan.ConfigManagementIntegrationId)

	if !plan.CmdbDiscovery.IsNull() && !plan.CmdbDiscovery.IsUnknown() {
		cfg.ConfigCmdbDiscovery = plan.CmdbDiscovery.ValueBoolPointer()
		any = true
	}

	if !any {
		return nil
	}

	return cfg
}

// integrationSettingNames are the integration id attributes, by name.
var integrationSettingNames = []string{
	"dns_integration_id",
	"cmdb_integration_id",
	"change_management_integration_id",
	"service_registry_integration_id",
	"config_management_integration_id",
}

// integrationSettingsChanged reports whether an update changes any of the
// integration settings: an id being cleared, or a planned id or discovery
// flag that is known and differs from the state.
func integrationSettingsChanged(plan, state GroupModel, pending clearable.Pending) bool {
	for _, name := range integrationSettingNames {
		if pending.Clears(name) {
			return true
		}
	}

	ids := [][2]types.Int64{
		{plan.DnsIntegrationId, state.DnsIntegrationId},
		{plan.CmdbIntegrationId, state.CmdbIntegrationId},
		{plan.ChangeManagementIntegrationId, state.ChangeManagementIntegrationId},
		{plan.ServiceRegistryIntegrationId, state.ServiceRegistryIntegrationId},
		{plan.ConfigManagementIntegrationId, state.ConfigManagementIntegrationId},
	}
	for _, id := range ids {
		if !id[0].IsUnknown() && !id[0].Equal(id[1]) {
			return true
		}
	}

	return !plan.CmdbDiscovery.IsUnknown() && !plan.CmdbDiscovery.Equal(state.CmdbDiscovery)
}

// readIntegrationSettings maps the API's config object onto the model: an id
// that is absent, empty or not a number reads as null.
func readIntegrationSettings(state *GroupModel, cfg *sdk.GetGroups200ResponseGroupConfig) {
	id := func(s *string) types.Int64 {
		if s == nil || *s == "" {
			return types.Int64Null()
		}

		v, err := strconv.ParseInt(*s, 10, 64)
		if err != nil {
			return types.Int64Null()
		}

		return types.Int64Value(v)
	}

	if cfg == nil {
		state.DnsIntegrationId = types.Int64Null()
		state.CmdbIntegrationId = types.Int64Null()
		state.ChangeManagementIntegrationId = types.Int64Null()
		state.ServiceRegistryIntegrationId = types.Int64Null()
		state.ConfigManagementIntegrationId = types.Int64Null()
		state.CmdbDiscovery = types.BoolValue(false)

		return
	}

	state.DnsIntegrationId = id(cfg.DnsIntegrationId)
	state.CmdbIntegrationId = id(cfg.ConfigCmdbId)
	state.ChangeManagementIntegrationId = id(cfg.ConfigCmId)
	state.ServiceRegistryIntegrationId = id(cfg.ServiceRegistryId)
	state.ConfigManagementIntegrationId = id(cfg.ConfigManagementId)

	state.CmdbDiscovery = types.BoolValue(cfg.ConfigCmdbDiscovery != nil && *cfg.ConfigCmdbDiscovery)
}
