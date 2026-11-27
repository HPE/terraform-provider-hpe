// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"

	"github.com/HPE/terraform-provider-hpe/morpheus/utils/configredact"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/errfmt"
	"github.com/HPE/terraform-provider-hpe/utils/convert"
	"github.com/HPE/terraform-provider-hpe/utils/schemadefaults"
)

const (
	readOperation     = "read cluster resource"
	populateOperation = "populate cluster resource"
)

func (r *Resource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data ClusterModel

	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Get timeout from HCL if set, the default is 45 minutes
	readTimeout, diags := data.Timeouts.Read(ctx, 45*time.Minute)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()

	client, err := r.NewClient(ctx)
	if err != nil {
		resp.Diagnostics.AddError("creating client failed", err.Error())

		return
	}

	state, read, found, diag := getClusterAsState(ctx, data.Id.ValueInt64(), client, data, true)
	if resp.Diagnostics.Append(diag...); resp.Diagnostics.HasError() {
		return
	}

	// The cluster was deleted out of band (Morpheus returned 404); remove it
	// from state so the next plan recreates it instead of erroring.
	if !found {
		tflog.Info(ctx, fmt.Sprintf("cluster %d not found, removing from state", data.Id.ValueInt64()))
		resp.State.RemoveResource(ctx)

		return
	}

	// Appliance-side drift detection: compare the current per-host
	// sshPasswordHash map of the cluster's hosts with the baseline recorded
	// after the provider last set the password. Any drift is recorded in
	// private state for ModifyPlan to act on (a warning only, since the
	// attribute is immutable); it is logged, not surfaced as an error, so a
	// read is never blocked by it.
	//
	// Three cases are distinguished, to avoid the 1+N host GETs when they can
	// teach nothing and to avoid reporting a host-set change as secret drift:
	//
	//   - No baseline recorded yet: nothing to compare against, so skip the
	//     per-host reads entirely. (A baseline is seeded no earlier than a
	//     successful Create/Update read-back; import never seeds one.)
	//   - The current server-id set differs from the id set in the baseline (a
	//     host was added or removed): re-baseline (wo.Observe) instead of
	//     comparing, since the map would differ for a reason that is not a
	//     secret change. Logged so the host-set change is visible.
	//   - The baseline does not parse as a per-host map: it can never be
	//     compared, so re-baseline it rather than warn on every read.
	//   - Otherwise: compare (wo.CheckDrift).
	//
	// An external Kubernetes registration has no hosts; its credentials are
	// echoed back in the cluster GET's config map, so that digest is compared
	// directly (see external_kubernetes.go).
	switch {
	case hasExternalKubernetesConfig(state):
		drifted, ddiags := wo.CheckDrift(ctx, resp.Private, newExternalKubernetesDigest(read.apiConfig))
		resp.Diagnostics.Append(ddiags...)
		if len(drifted) > 0 {
			tflog.Info(ctx, "cluster: write-only secret changed on the appliance",
				map[string]any{"cluster": data.Id.ValueInt64(), "attributes": drifted})
		}
	default:
		observedIDs, haveBaseline, unknownIDs := observedHostIDs(ctx, resp.Private)
		if !haveBaseline {
			break
		}

		digest := clusterHostHashes(ctx, client, data.Id.ValueInt64())

		switch {
		case digest.present && unknownIDs:
			tflog.Warn(ctx, "cluster: unreadable write-only drift baseline, re-baselining",
				map[string]any{"cluster": data.Id.ValueInt64()})
			resp.Diagnostics.Append(wo.Observe(ctx, resp.Private, digest)...)
		case digest.present && !sameIDs(observedIDs, digestHostIDs(digest)):
			// Host set changed: re-baseline rather than report spurious drift.
			tflog.Info(ctx, "cluster: host set changed, re-baselining write-only drift detection",
				map[string]any{
					"cluster": data.Id.ValueInt64(),
					"was":     observedIDs, "now": digestHostIDs(digest),
				})
			resp.Diagnostics.Append(wo.Observe(ctx, resp.Private, digest)...)
		default:
			drifted, ddiags := wo.CheckDrift(ctx, resp.Private, digest)
			resp.Diagnostics.Append(ddiags...)
			if len(drifted) > 0 {
				tflog.Info(ctx, "cluster: write-only secret changed on the appliance",
					map[string]any{"cluster": data.Id.ValueInt64(), "attributes": drifted})
			}
		}
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Fill any schema-declared default the API omitted (null in state) so an
	// imported resource does not plan a change nobody made. MORPH-16192.
	resp.Diagnostics.Append(
		schemadefaults.Apply(ctx, ClusterResourceSchema(ctx), &resp.State)...,
	)
}

// clusterRead is what getClusterAsState hands back alongside the state: the
// pieces of the GET response the callers need that have no place in state.
type clusterRead struct {
	// apiConfig is the cluster's config map as the API returned it. For an
	// external Kubernetes cluster it carries the registered credentials, which
	// Read digests for drift detection and never copies into state.
	apiConfig map[string]any
}

// getClusterAsState reads the cluster into state. refresh is true from Read:
// it is the only read that may record the appliance's membership of an HKS
// cluster over the configured one (see readHKSConfig); after Create or Update
// the configured attributes must come back as planned.
func getClusterAsState(
	ctx context.Context,
	id int64,
	client *sdk.APIClient,
	plan ClusterModel,
	refresh bool,
) (ClusterModel, clusterRead, bool, diag.Diagnostics) {
	var state ClusterModel
	var read clusterRead
	var diags diag.Diagnostics

	importing := plan.Name.IsNull()

	clusterResp, httpResp, err := client.ClustersAPI.GetCluster(ctx, id).Execute()
	if errfmt.IsNotFound(httpResp) {
		return state, read, false, diags
	}
	if err != nil || httpResp.StatusCode != http.StatusOK {
		diags.AddError(
			readOperation,
			fmt.Sprintf("cluster %d GET failed: ", id)+errfmt.ErrMsg(err, httpResp),
		)

		return state, read, false, diags
	}

	cluster := clusterResp.Cluster
	if cluster == nil {
		diags.AddError(
			readOperation,
			fmt.Sprintf("cluster %d missing cluster in response", id),
		)

		return state, read, false, diags
	}

	read.apiConfig = cluster.Config

	// top-level fields
	state.Id = convert.Int64ToType(cluster.Id)

	clusterTypeName := ""
	if clusterType := cluster.Type.Get(); clusterType != nil && clusterType.Name != nil {
		clusterTypeName = *clusterType.Name
	}
	clusterTypeCodeFromName := clusterTypeCodeForName(clusterTypeName)
	state.ClusterTypeCode = convert.StrToType(&clusterTypeCodeFromName)

	state.CloudId = convert.Int64ToType(nil)
	if cluster.Zone != nil {
		state.CloudId = convert.Int64ToType(cluster.Zone.Id)
	}
	state.Uuid = convert.StrToType(cluster.Uuid)
	state.Description = convert.StrToType(cluster.Description.Get())

	var siteID *int64
	if site := cluster.Site.Get(); site != nil {
		siteID = site.Id
	}
	state.GroupId = convert.Int64ToType(siteID)

	state.LayoutId = convert.Int64ToType(nil)
	if cluster.Layout != nil {
		state.LayoutId = convert.Int64ToType(cluster.Layout.Id)
	}
	state.Name = convert.StrToType(cluster.Name)
	state.ServiceUrl = convert.StrToType(cluster.ServiceUrl.Get())

	// requires replace, and not present in GET
	state.WorkflowId = plan.WorkflowId

	// timeout
	state.Timeouts = plan.Timeouts

	// remove_unmanaged_nodes is a provider-side setting: carried from the plan.
	state.RemoveUnmanagedNodes = plan.RemoveUnmanagedNodes

	// HKS: the bootstrap settings come from the plan, the workers from Morpheus.
	configHKS, configDiags := readHKSConfig(ctx, client, id, plan, refresh)
	diags.Append(configDiags...)
	if diags.HasError() {
		return state, read, false, diags
	}
	state.ConfigHks = configHKS

	// handle different types of cluster configs...
	switch {
	case clusterTypeCodeFromName == clusterTypeCodeMVM &&
		(!plan.ConfigHvm.IsNull() || importing):

		// doesn't require replace - cpu_arch, cpu_model, dynamic_placement
		var cpuArchVal string
		if v, ok := cluster.Config["cpuArch"].(string); ok {
			cpuArchVal = v
		}

		var cpuModelVal string
		if v, ok := cluster.Config["cpuModel"].(string); ok {
			cpuModelVal = v
		}

		var dynamicPlacementModeVal string
		if v, ok := cluster.Config["dynamicPlacementMode"].(string); ok {
			dynamicPlacementModeVal = v
		}

		var powerPolicyVal string
		if v, ok := cluster.Config["powerPolicy"].(string); ok {
			powerPolicyVal = v
		}

		var configHvmVal ConfigHvmValue
		if importing {

			var computeInterfaceNameVal string
			if v, ok := cluster.Config["computeInterfaceName"].(string); ok {
				computeInterfaceNameVal = v
			}

			var storageInterfaceNameVal string
			if v, ok := cluster.Config["storageInterfaceName"].(string); ok {
				storageInterfaceNameVal = v
			}

			var overlayInterfaceNameVal string
			if v, ok := cluster.Config["overlayInterfaceName"].(string); ok {
				overlayInterfaceNameVal = v
			}

			var computeVlansVal string
			if v, ok := cluster.Config["computeVlans"].(string); ok {
				computeVlansVal = v
			}

			// HVM 2.0 network configuration, echoed back in the config map.
			var virtSwitchNameVal string
			if v, ok := cluster.Config["virtSwitchName"].(string); ok {
				virtSwitchNameVal = v
			}

			var dns1Val string
			if v, ok := cluster.Config["dns1"].(string); ok {
				dns1Val = v
			}

			var dns2Val string
			if v, ok := cluster.Config["dns2"].(string); ok {
				dns2Val = v
			}

			var dns3Val string
			if v, ok := cluster.Config["dns3"].(string); ok {
				dns3Val = v
			}

			var searchDomainVal string
			if v, ok := cluster.Config["searchDomain"].(string); ok {
				searchDomainVal = v
			}

			var ntp1Val string
			if v, ok := cluster.Config["ntp1"].(string); ok {
				ntp1Val = v
			}

			var ntp2Val string
			if v, ok := cluster.Config["ntp2"].(string); ok {
				ntp2Val = v
			}

			var proxyVal string
			if v, ok := cluster.Config["proxy"].(string); ok {
				proxyVal = v
			}

			var noProxyVal string
			if v, ok := cluster.Config["noProxy"].(string); ok {
				noProxyVal = v
			}

			// read as many values as possible from API
			configHvmVal, diags = NewConfigHvmValue(ConfigHvmValue{}.AttributeTypes(ctx), map[string]attr.Value{
				// can't read createUser from config GET
				"compute_interface_name": convert.StrToType(&computeInterfaceNameVal),
				"storage_interface_name": convert.StrToType(&storageInterfaceNameVal),
				"overlay_interface_name": convert.StrToType(&overlayInterfaceNameVal),
				"compute_vlans":          convert.StrToType(&computeVlansVal),
				// can't read vcpuPlacementMode from config GET
				"dynamic_placement": convert.StringToBool(ctx, dynamicPlacementModeVal),
				"cpu_arch":          convert.StrToType(&cpuArchVal),
				"cpu_model":         convert.StrToType(&cpuModelVal),
				"power_policy":      convert.StrToType(&powerPolicyVal),
				"virt_switch_name":  convert.StrToType(&virtSwitchNameVal),
				"dns1":              convert.StrToType(&dns1Val),
				"dns2":              convert.StrToType(&dns2Val),
				"dns3":              convert.StrToType(&dns3Val),
				"search_domain":     convert.StrToType(&searchDomainVal),
				"ntp1":              convert.StrToType(&ntp1Val),
				"ntp2":              convert.StrToType(&ntp2Val),
				"proxy":             convert.StrToType(&proxyVal),
				"no_proxy":          convert.StrToType(&noProxyVal),
			})

		} else {
			// Normal (non-import) read. Fields that the config GET does not
			// echo back reliably -- create_user and vcpu_placement_mode are
			// never returned, and the HVM 2.0 network fields are
			// requires_replace so the planned value is authoritative -- are
			// carried over from plan rather than re-derived from the API map.
			// Only the import branch above, where there is no prior plan to
			// trust, sources every field from the config map. Import is
			// currently unsupported for this resource, so that branch is the
			// exceptional path.
			configHvmVal, diags = NewConfigHvmValue(ConfigHvmValue{}.AttributeTypes(ctx), map[string]attr.Value{
				"create_user":            plan.ConfigHvm.CreateUser,
				"compute_interface_name": plan.ConfigHvm.ComputeInterfaceName,
				"storage_interface_name": plan.ConfigHvm.StorageInterfaceName,
				"overlay_interface_name": plan.ConfigHvm.OverlayInterfaceName,
				"compute_vlans":          plan.ConfigHvm.ComputeVlans,
				"vcpu_placement_mode":    plan.ConfigHvm.VcpuPlacementMode,
				"dynamic_placement":      convert.StringToBool(ctx, dynamicPlacementModeVal),
				"cpu_arch":               convert.StrToType(&cpuArchVal),
				"cpu_model":              convert.StrToType(&cpuModelVal),
				"power_policy":           convert.StrToType(&powerPolicyVal),
				"virt_switch_name":       plan.ConfigHvm.VirtSwitchName,
				"dns1":                   plan.ConfigHvm.Dns1,
				"dns2":                   plan.ConfigHvm.Dns2,
				"dns3":                   plan.ConfigHvm.Dns3,
				"search_domain":          plan.ConfigHvm.SearchDomain,
				"ntp1":                   plan.ConfigHvm.Ntp1,
				"ntp2":                   plan.ConfigHvm.Ntp2,
				"proxy":                  plan.ConfigHvm.Proxy,
				"no_proxy":               plan.ConfigHvm.NoProxy,
			})
		}

		if diags.HasError() {
			return state, read, false, diags
		}

		state.ConfigHvm = configHvmVal
	// External Kubernetes registration: the API echoes the credentials back in
	// the config map (MORPH-19991), so nothing from it is copied into state.
	// api_url is requires_replace and the credentials are write-only, so the
	// planned block is authoritative.
	case clusterTypeCodeFromName == clusterTypeCodeExternalKubernetes && (importing || !plan.ConfigExternalKubernetes.IsNull()):
		state.ConfigExternalKubernetes = plan.ConfigExternalKubernetes
		if importing {
			apiURL, _ := cluster.Config["apiUrl"].(string)
			if apiURL == "" {
				apiURL = state.ServiceUrl.ValueString()
			}
			configValue, configDiags := NewConfigExternalKubernetesValue(
				ConfigExternalKubernetesValue{}.AttributeTypes(ctx), map[string]attr.Value{
					"api_url":           types.StringValue(apiURL),
					"api_token_wo":      types.StringNull(),
					"service_access_wo": types.StringNull(),
				})
			diags.Append(configDiags...)
			state.ConfigExternalKubernetes = configValue
			if diags.HasError() {
				return state, read, false, diags
			}
		}
	// for importing to static blocks, handle generic config last
	case !plan.Config.IsNull() || importing:
		state.Config = basetypes.NewDynamicNull()

		cfg := cluster.Config
		if cfg == nil {
			diags.AddError(
				readOperation,
				"cluster: generic config missing from API response",
			)

			return state, read, false, diags
		}

		// Set plan config to state if it's not null.
		// This means that on Read, we don't get clashes with
		// additional or missing properties from the GET config block.
		// i.e. only manage in state what we've set in the config.
		if !plan.Config.IsNull() && !plan.Config.IsUnknown() {
			state.Config = plan.Config

			// A cluster imported before credentials were withheld carries them
			// in state from here on; say so rather than silently rewriting the
			// configured value, which would plan a change on every run for a
			// configuration that names the key itself.
			warnCredentialsInConfig(ctx, cluster.Id, plan.Config, &diags)
		} else {
			// importing: the appliance's config is adopted as it stands, less
			// any credential it carries — an External Kubernetes cluster's
			// token and kubeconfig, say — which must not reach state
			// (MORPH-19991). Those cannot be managed through the free-form
			// config anyway.
			safeCfg, withheld := configredact.Cluster(cfg)
			if len(withheld) > 0 {
				tflog.Debug(ctx, "cluster config: credential keys withheld from state on import", map[string]any{
					"cluster": cluster.Id, "keys": withheld,
				})
			}

			o, err := convert.MapToDynamic(ctx, safeCfg)
			if err != nil {
				diags.AddError(populateOperation, err.Error())
			}

			state.Config = o
		}

	}

	server, serverDiags := buildReadClusterServer(ctx, plan)
	diags.Append(serverDiags...)
	if diags.HasError() {
		return state, read, false, diags
	}

	state.Server = server
	if importing && clusterTypeCodeFromName == clusterTypeCodeExternalKubernetes {
		for _, host := range cluster.Servers {
			if host.Id == nil {
				continue
			}
			hostResponse, _, hostErr := client.HostsAPI.GetHost(ctx,
				sdk.GetHostIdParameter{Int64: host.Id}).Execute()
			if hostErr != nil {
				diags.AddError(readOperation, "Could not read the external cluster's service plan: "+hostErr.Error())

				return state, read, false, diags
			}
			if hostResponse == nil || hostResponse.Server == nil || hostResponse.Server.Plan == nil ||
				hostResponse.Server.Plan.Id.Get() == nil {
				continue
			}
			serverObject, objectDiags := NewServerValueNull().ToObjectValue(ctx)
			diags.Append(objectDiags...)
			serverAttributes := make(map[string]attr.Value)
			for name, attributeType := range serverObject.AttributeTypes(ctx) {
				value, valueErr := attributeType.ValueFromTerraform(ctx,
					tftypes.NewValue(attributeType.TerraformType(ctx), nil))
				if valueErr != nil {
					diags.AddError(populateOperation, valueErr.Error())

					return state, read, false, diags
				}
				serverAttributes[name] = value
			}
			serverAttributes["service_plan_id"] = convert.Int64ToType(hostResponse.Server.Plan.Id.Get())
			state.Server, serverDiags = NewServerValue(serverObject.AttributeTypes(ctx), serverAttributes)
			diags.Append(serverDiags...)

			break
		}
	}

	// labels
	respLabels := cluster.Labels
	labels, err := convert.SetToStrSlice(plan.Labels)
	if err != nil {
		diags.AddError(
			populateOperation,
			"could not parse a slice of labels",
		)

		return state, read, false, diags
	}

	// Morpheus API may change the casing of the labels, to avoid Terraform
	// throwing a gasket we convert the casing of labels to be as specified
	// by the user.
	for _, label := range labels {
		for i, respLabel := range respLabels {
			if strings.EqualFold(label, respLabel) {
				if label != respLabel {
					respLabels[i] = label
				}
			}
		}
	}

	state.Labels = convert.StrSliceToSet(respLabels)

	// write_only_revision is not in the API; carried from prior state.
	state.WriteOnlyRevision = plan.WriteOnlyRevision

	// host_profile_id is managed via the dedicated cluster host-profile
	// endpoints, not the cluster GET body. Read it unconditionally so state
	// reflects the profile the appliance actually has attached -- including one
	// attached or detached out of band -- and drift surfaces as a diff.
	//
	// The read degrades safely on appliances that predate host profiles: the
	// GET route is only registered from 9.1.0 onward, so an older appliance
	// leaves the path unmatched and returns 404, which readClusterHostProfile
	// treats (via errfmt.IsNotFound) as "none attached" -> a null id rather
	// than an error. Clusters managed against such appliances simply never
	// carry a host_profile_id, which matches reality.
	hpState, hpDiags := readClusterHostProfile(ctx, id, client)
	diags.Append(hpDiags...)
	state.HostProfileId = hpState

	return state, read, true, diags
}

func buildReadClusterServer(
	ctx context.Context,
	plan ClusterModel,
) (ServerValue, diag.Diagnostics) {
	importing := plan.Name.IsNull()

	if importing || plan.Server.IsNull() {
		return NewServerValueNull(), nil
	} else {
		return NewServerValue(ServerValue{}.AttributeTypes(ctx), map[string]attr.Value{
			// the requires replace properties...
			"data_device":              plan.Server.DataDevice,
			"hostname":                 plan.Server.Hostname,
			"lvm_enabled":              plan.Server.LvmEnabled,
			"name":                     plan.Server.Name,
			"management_net_interface": plan.Server.ManagementNetInterface,
			"network_domain":           plan.Server.NetworkDomain,
			"network_interfaces":       plan.Server.NetworkInterfaces,
			"security_groups":          plan.Server.SecurityGroups,
			"service_plan_id":          plan.Server.ServicePlanId,
			"software_raid_enabled":    plan.Server.SoftwareRaidEnabled,
			"ssh_port":                 plan.Server.SshPort,
			"ssh_password_wo":          plan.Server.SshPasswordWo, // write-only
			"ssh_password_wo_version":  plan.Server.SshPasswordWoVersion,
			"ssh_hosts":                plan.Server.SshHosts,
			"ssh_key_pair_id":          plan.Server.SshKeyPairId,
			"ssh_username":             plan.Server.SshUsername,
			"tags":                     plan.Server.Tags,
			"user_group_id":            plan.Server.UserGroupId,
			"visibility":               plan.Server.Visibility,
			"volumes":                  plan.Server.Volumes,
		})
	}
}

// Maintains a local mapping of cluster type names to their codes
// so that we don't have to perform additional API calls.
// The "type" field in cluster GET only provides name and id,
// so without this we'd need to get the code from an additional API call.
func clusterTypeCodeForName(name string) string {
	switch name {
	case "HVM":
		return clusterTypeCodeMVM
	case "Kubernetes Cluster":
		return clusterTypeCodeKubernetes
	case "AKS Cluster":
		return clusterTypeCodeAKS
	case "GKE Cluster":
		return clusterTypeCodeGKE
	case "External Kubernetes Cluster":
		return clusterTypeCodeExternalKubernetes
	case "EKS Cluster":
		return clusterTypeCodeEKS
	case "Docker Cluster":
		return clusterTypeCodeDocker
	default:
		return "Unknown cluster type name to code mapping."
	}
}

// warnCredentialsInConfig warns when the config carried in state holds
// credential keys: either a configuration that writes them (where a typed
// block with write-only attributes belongs), or a cluster imported before
// such keys were withheld, which `terraform state rm` and a fresh import
// clears.
func warnCredentialsInConfig(ctx context.Context, id *int64, cfg basetypes.DynamicValue, diags *diag.Diagnostics) {
	raw, err := convert.ValueToAny(ctx, cfg.UnderlyingValue())
	if err != nil {
		return
	}

	m, ok := raw.(map[string]any)
	if !ok {
		return
	}

	if _, withheld := configredact.Cluster(m); len(withheld) > 0 {
		diags.AddWarning(
			"cluster config holds credentials",
			fmt.Sprintf("cluster %d: config carries %s in Terraform state. "+
				"A cluster imported before the provider withheld credentials keeps what it imported; "+
				"remove it from state and import it again to drop them. "+
				"Credentials written into config by the configuration itself are stored as written; "+
				"a typed block with write-only attributes is the way to supply them.",
				derefID(id), strings.Join(withheld, ", ")),
		)
	}
}

func derefID(id *int64) int64 {
	if id == nil {
		return 0
	}

	return *id
}
