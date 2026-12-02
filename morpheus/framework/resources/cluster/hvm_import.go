// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/errfmt"
	"github.com/HPE/terraform-provider-hpe/utils/convert"
)

func nullHVMAttributes(ctx context.Context, attributeTypes map[string]attr.Type) (map[string]attr.Value, diag.Diagnostics) {
	values := make(map[string]attr.Value, len(attributeTypes))
	var diags diag.Diagnostics
	for name, typ := range attributeTypes {
		value, err := typ.ValueFromTerraform(ctx, tftypes.NewValue(typ.TerraformType(ctx), nil))
		if err != nil {
			diags.AddError("Cannot populate HVM import", "Cannot construct attribute "+name)

			return nil, diags
		}
		values[name] = value
	}

	return values, diags
}

// Import only the explicit typed allowlist. Bootstrap credentials and arbitrary
// config values are never copied into Terraform state. Missing values are null,
// not empty strings or invented defaults.
func importHVMConfig(ctx context.Context, config map[string]any) (ConfigHvmValue, diag.Diagnostics) {
	values, diags := nullHVMAttributes(ctx, ConfigHvmValue{}.AttributeTypes(ctx))
	if diags.HasError() {
		return NewConfigHvmValueNull(), diags
	}
	for name, wire := range map[string]string{
		"cpu_arch": "cpuArch", "cpu_model": "cpuModel", "power_policy": "powerPolicy",
		"storage_interface_name": "storageInterfaceName", "compute_interface_name": "computeInterfaceName",
		"compute_vlans": "computeVlans", "overlay_interface_name": "overlayInterfaceName",
		"vcpu_placement_mode": "vcpuPlacementMode", "virt_switch_name": "virtSwitchName",
		"dns1": "dns1", "dns2": "dns2", "dns3": "dns3", "search_domain": "searchDomain",
		"ntp1": "ntp1", "ntp2": "ntp2", "proxy": "proxy", "no_proxy": "noProxy",
	} {
		if value, ok := config[wire].(string); ok && value != "" {
			values[name] = types.StringValue(value)
		}
	}
	if mode, ok := config["dynamicPlacementMode"].(string); ok && (mode == "on" || mode == "off") {
		values["dynamic_placement"] = types.BoolValue(mode == "on")
	}
	if value, ok := config["createUser"].(bool); ok {
		values["create_user"] = types.BoolValue(value)
	}

	return NewConfigHvmValue(ConfigHvmValue{}.AttributeTypes(ctx), values)
}

// The server block describes shared bootstrap inputs, not an arbitrary first
// host. Read every member and require agreement for the recoverable settings.
// Other creation-only inputs (volumes, per-host hostname, scripts) remain null.
func importHVMServer(ctx context.Context, client *sdk.APIClient, clusterID int64) (ServerValue, diag.Diagnostics) {
	values, diags := nullHVMAttributes(ctx, ServerValue{}.AttributeTypes(ctx))
	if diags.HasError() {
		return NewServerValueNull(), diags
	}
	hosts, err := listHVMHosts(ctx, client, clusterID)
	if err != nil || len(hosts) == 0 {
		diags.AddError("Cannot import HVM hosts", "A complete, nonempty hypervisor inventory is required.")

		return NewServerValueNull(), diags
	}
	var shared map[string]attr.Value
	entries := make([]sshHostEntry, 0, len(hosts))
	for _, host := range hosts {
		if err := hvmHostReady(&host); err != nil {
			diags.AddError("Cannot import an unhealthy HVM cluster",
				fmt.Sprintf("Host %d is not ready; resolve its provisioning state first.", host.id))

			return NewServerValueNull(), diags
		}
		response, httpResponse, err := client.HostsAPI.GetHost(ctx, sdk.GetHostIdParameter{Int64: &host.id}).Execute()
		if err := errfmt.CheckResponse(err, httpResponse); err != nil || response == nil || response.Server == nil ||
			response.Server.Id == nil || *response.Server.Id != host.id {
			diags.AddError("Cannot import HVM hosts", fmt.Sprintf("Could not verify settings of host %d.", host.id))

			return NewServerValueNull(), diags
		}
		s := response.Server
		if s.Plan == nil || s.Plan.Id.Get() == nil {
			diags.AddError("Cannot import HVM hosts", fmt.Sprintf("Host %d has no readable service plan.", host.id))

			return NewServerValueNull(), diags
		}
		current := map[string]attr.Value{
			"service_plan_id":       convert.Int64ToType(s.Plan.Id.Get()),
			"ssh_username":          convert.StrToType(s.SshUsername.Get()),
			"ssh_port":              convert.Int64ToType(s.SshPort),
			"ssh_key_pair_id":       types.Int64Null(),
			"data_device":           convert.StrToType(s.DataDevice),
			"lvm_enabled":           types.BoolPointerValue(s.LvmEnabled),
			"software_raid_enabled": types.BoolPointerValue(s.SoftwareRaid),
			"visibility":            convert.StrToType(s.Visibility),
		}
		if s.SshKeyPair != nil {
			current["ssh_key_pair_id"] = convert.Int64ToType(s.SshKeyPair.Id)
		}
		if shared == nil {
			shared = current
		} else {
			for name, value := range current {
				if !value.Equal(shared[name]) {
					diags.AddError("HVM hosts have different bootstrap settings",
						"Cannot represent a shared server."+name+" value. Align host settings before importing; no changes made.")

					return NewServerValueNull(), diags
				}
			}
		}
		entries = append(entries, sshHostEntry{
			address: host.addresses[0], spelling: host.addresses[0].String(), name: host.name, valid: true,
		})
	}
	for name, value := range shared {
		values[name] = value
	}
	managed, md := newSSHHostsSet(ctx, entries)
	all, ad := newSSHHostsAllSet(ctx, entries)
	diags.Append(md...)
	diags.Append(ad...)
	values["ssh_hosts"], values["ssh_hosts_all"] = managed, all
	server, sd := NewServerValue(ServerValue{}.AttributeTypes(ctx), values)
	diags.Append(sd...)

	return server, diags
}
