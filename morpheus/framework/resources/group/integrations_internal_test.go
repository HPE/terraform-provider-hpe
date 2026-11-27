// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package group

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/clearable"
)

// settled is a group whose integration settings are as the appliance holds
// them: a configuration management integration and discovery on.
func settled() GroupModel {
	return GroupModel{
		Name:                          types.StringValue("g"),
		DnsIntegrationId:              types.Int64Null(),
		CmdbIntegrationId:             types.Int64Null(),
		ChangeManagementIntegrationId: types.Int64Null(),
		ServiceRegistryIntegrationId:  types.Int64Null(),
		ConfigManagementIntegrationId: types.Int64Value(7),
		CmdbDiscovery:                 types.BoolValue(true),
	}
}

// cmdb_discovery has no schema default. With one, a group that already had
// discovery on was planned to false by any configuration that did not mention
// the attribute, and the next apply switched it off. It keeps the appliance's
// value instead.
func TestUnitCmdbDiscoveryHasNoDefault(t *testing.T) {
	t.Parallel()

	attr, ok := GroupResourceSchema(context.Background()).Attributes["cmdb_discovery"].(schema.BoolAttribute)
	if !ok {
		t.Fatal("cmdb_discovery is not a bool attribute")
	}

	if attr.Default != nil {
		t.Error("cmdb_discovery has a default: a configuration that does not set it would switch discovery off")
	}

	if !attr.Optional || !attr.Computed || len(attr.PlanModifiers) == 0 {
		t.Errorf("cmdb_discovery: optional=%v computed=%v modifiers=%d, want optional, computed and a state-keeping modifier",
			attr.Optional, attr.Computed, len(attr.PlanModifiers))
	}
}

// The appliance replaces a group's whole config with the object it is sent,
// so an update that changes none of the integration settings must carry no
// config at all: a rename used to send it every time.
func TestUnitIntegrationSettingsForUpdateSendsNothingWhenUnchanged(t *testing.T) {
	t.Parallel()

	state := settled()
	plan := settled()
	plan.Name = types.StringValue("renamed")

	if cfg := integrationSettingsForUpdate(plan, state, clearable.Pending{}); cfg != nil {
		t.Errorf("rename only: config = %+v, want nil", cfg)
	}

	// Discovery not configured and not yet known: still nothing to send.
	plan.CmdbDiscovery = types.BoolUnknown()
	if cfg := integrationSettingsForUpdate(plan, state, clearable.Pending{}); cfg != nil {
		t.Errorf("discovery unknown: config = %+v, want nil", cfg)
	}
}

// When one setting changes, the object carries every setting the plan knows,
// because the appliance keeps only what it is sent.
func TestUnitIntegrationSettingsForUpdateSendsAllWhenOneChanges(t *testing.T) {
	t.Parallel()

	body := func(cfg *sdk.UpdateGroupsRequestGroupConfig) string {
		t.Helper()

		if cfg == nil {
			t.Fatal("config = nil, want the settings")
		}

		b, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}

		return string(b)
	}

	// A DNS integration is added: the existing configuration management id
	// and the discovery flag go with it.
	state := settled()
	plan := settled()
	plan.DnsIntegrationId = types.Int64Value(3)

	got := body(integrationSettingsForUpdate(plan, state, clearable.Pending{}))
	for _, want := range []string{`"dnsIntegrationId":"3"`, `"configManagementId":"7"`, `"configCmdbDiscovery":true`} {
		if !strings.Contains(got, want) {
			t.Errorf("DNS added: %s is missing %s", got, want)
		}
	}

	// Discovery switched off: the id is re-sent with it.
	plan = settled()
	plan.CmdbDiscovery = types.BoolValue(false)

	got = body(integrationSettingsForUpdate(plan, state, clearable.Pending{}))
	for _, want := range []string{`"configManagementId":"7"`, `"configCmdbDiscovery":false`} {
		if !strings.Contains(got, want) {
			t.Errorf("discovery off: %s is missing %s", got, want)
		}
	}

	// An id removed from the configuration is cleared with "".
	plan = settled()
	plan.ConfigManagementIntegrationId = types.Int64Null()
	pending := clearable.Pending{
		"config_management_integration_id": clearable.Attribute{Name: "config_management_integration_id", Mode: clearable.Clear},
	}

	got = body(integrationSettingsForUpdate(plan, state, pending))
	if !strings.Contains(got, `"configManagementId":""`) {
		t.Errorf("id cleared: %s does not clear configManagementId", got)
	}
}

// On create only what is configured is sent; discovery left unset is unknown
// in the plan and is not sent, so the appliance applies its own default.
func TestUnitIntegrationSettingsForCreate(t *testing.T) {
	t.Parallel()

	none := GroupModel{CmdbDiscovery: types.BoolUnknown()}
	if cfg := integrationSettingsForCreate(none); cfg != nil {
		t.Errorf("nothing configured: config = %+v, want nil", cfg)
	}

	cfg := integrationSettingsForCreate(GroupModel{
		CmdbIntegrationId: types.Int64Value(4),
		CmdbDiscovery:     types.BoolValue(true),
	})
	if cfg == nil || cfg.ConfigCmdbId == nil || *cfg.ConfigCmdbId != "4" ||
		cfg.ConfigCmdbDiscovery == nil || !*cfg.ConfigCmdbDiscovery || cfg.DnsIntegrationId != nil {
		t.Errorf("configured: config = %+v", cfg)
	}
}

// readIntegrationSettings: ids are decimal strings on the appliance; an
// absent, empty or non-numeric one reads as null, and discovery is always a
// known boolean so nothing is left unknown after apply.
func TestUnitReadIntegrationSettings(t *testing.T) {
	t.Parallel()

	var state GroupModel

	readIntegrationSettings(&state, nil)

	if !state.DnsIntegrationId.IsNull() || !state.ConfigManagementIntegrationId.IsNull() ||
		state.CmdbDiscovery.IsNull() || state.CmdbDiscovery.ValueBool() {
		t.Errorf("no config object: %+v", state)
	}

	on := true

	readIntegrationSettings(&state, &sdk.GetGroups200ResponseGroupConfig{
		DnsIntegrationId:    sdk.PtrString("12"),
		ConfigCmdbId:        sdk.PtrString(""),
		ConfigCmId:          sdk.PtrString("ServiceNow"),
		ConfigCmdbDiscovery: &on,
	})

	if state.DnsIntegrationId.ValueInt64() != 12 {
		t.Errorf("numeric id: dns_integration_id = %v, want 12", state.DnsIntegrationId)
	}

	if !state.CmdbIntegrationId.IsNull() {
		t.Errorf("empty id: cmdb_integration_id = %v, want null", state.CmdbIntegrationId)
	}

	if !state.ChangeManagementIntegrationId.IsNull() {
		t.Errorf("non-numeric id: change_management_integration_id = %v, want null", state.ChangeManagementIntegrationId)
	}

	if !state.ServiceRegistryIntegrationId.IsNull() || !state.CmdbDiscovery.ValueBool() {
		t.Errorf("absent id and discovery on: %+v", state)
	}
}
