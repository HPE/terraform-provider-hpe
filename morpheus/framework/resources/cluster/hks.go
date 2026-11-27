// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster

// HPE Kubernetes Service (HKS) clusters: the config_hks block.
//
// config_hks holds the Kubernetes settings shared by every HKS cluster and
// exactly one node source. The only node source today is `manual`: HKS is
// installed over SSH onto machines that already exist, using a layout whose
// provision type is Manual.
//
// The selected layout is the source of truth. It decides how many masters
// and workers are needed, whether the layout takes an API load balancer
// (Hybrid HA), and whether the cluster may act as an image server for an
// air-gapped bootstrap (Hybrid layouts, "offlineSupported").
//
// Workers of a manual cluster can be added and removed in place; every other
// config_hks change replaces the cluster.

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cenkalti/backoff/v5"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"

	"github.com/HPE/terraform-provider-hpe/morpheus/utils/errfmt"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/sdkfuncs"
)

const (
	// hksDefaultTimeout is the default create and update timeout. Installing
	// Kubernetes on every node takes far longer than an HVM cluster.
	hksDefaultTimeout = 90 * time.Minute

	// hksAPIPort is the Kubernetes API port behind the load balancer.
	hksAPIPort = 6443

	// Server defaults applied to HKS requests only, so existing HVM and
	// generic configurations keep sending exactly what they send today.
	hksDefaultSSHPort          = int64(22)
	hksDefaultDataDevice       = "/dev/sdb"
	hksDefaultNetworkInterface = "eth0"

	hksNodeTypeMaster   = "master"
	hksNodeTypeWorker   = "worker"
	provisionTypeManual = "manual"

	// hksLoadBalancerOption is the layout option that marks a layout as
	// taking an API load balancer.
	hksLoadBalancerOption = "loadBalancerId"

	hksWorkerOperation = "update HKS workers"
)

var (
	hksPath                  = path.Root("config_hks")
	hksLoadBalancerPath      = hksPath.AtName("load_balancer")
	hksImageServerPath       = hksPath.AtName("image_server_enabled")
	hksManualPath            = hksPath.AtName("manual")
	hksManualMasterHostsPath = hksManualPath.AtName("master_hosts")
	hksManualWorkerHostsPath = hksManualPath.AtName("worker_hosts")
	serverPath               = path.Root("server")
)

// The worker waits are variables so tests can shorten them.
var (
	// hksWorkerPollInterval is how often the cluster's workers are re-read
	// while an added or removed worker is awaited.
	hksWorkerPollInterval = 10 * time.Second
	// hksWorkerAddTimeout bounds the wait for an added worker to come up.
	hksWorkerAddTimeout = 15 * time.Minute
	// hksWorkerRemoveRetryAfter is how long a removal may leave the worker in
	// the cluster before the removal is issued again, and
	// hksWorkerRemoveAttempts how many times it is issued. Morpheus drains the
	// node and then deletes it from Kubernetes under the node name it has
	// recorded for the server; a worker added since the cluster was last
	// synced has no recorded name yet, so that delete misses and the removal
	// ends without removing the worker, with nothing reported to the caller.
	// The cluster syncs every few minutes, after which the same request
	// succeeds.
	hksWorkerRemoveRetryAfter = 3 * time.Minute
	hksWorkerRemoveAttempts   = 5
)

// errHKSWorkerStillPresent is returned by waitForHKSWorker when a removed
// worker is still in the cluster once the wait is over.
var errHKSWorkerStillPresent = errors.New("worker still present")

var (
	hksWorkerReadyStatuses  = []string{clusterStatusProvisioned, clusterStatusOk, clusterStatusRunning}
	hksWorkerFailedStatuses = []string{clusterStatusFailed, clusterStatusDenied, clusterStatusCancelled, "error"}
)

// ---------------------------------------------------------------------------
// Models
// ---------------------------------------------------------------------------

// HKSConfigModel is config_hks.
type HKSConfigModel struct {
	PodCidr              types.String `tfsdk:"pod_cidr"`
	ServiceCidr          types.String `tfsdk:"service_cidr"`
	ClusterRepoAccountId types.Int64  `tfsdk:"cluster_repo_account_id"`
	ImageServerEnabled   types.Bool   `tfsdk:"image_server_enabled"`
	CreateUser           types.Bool   `tfsdk:"create_user"`
	LoadBalancer         types.Object `tfsdk:"load_balancer"`
	Manual               types.Object `tfsdk:"manual"`
}

// HKSLoadBalancerModel is config_hks.load_balancer.
type HKSLoadBalancerModel struct {
	TypeId         types.String `tfsdk:"type_id"`
	LoadBalancerId types.Int64  `tfsdk:"load_balancer_id"`
	VipAddress     types.String `tfsdk:"vip_address"`
	VipPoolId      types.Int64  `tfsdk:"vip_pool_id"`
}

// HKSManualModel is config_hks.manual: the existing machines to install onto.
// WorkerHosts is the set Terraform manages; WorkerHostsAll is every worker the
// appliance reports, computed.
type HKSManualModel struct {
	MasterHosts    types.Set `tfsdk:"master_hosts"`
	WorkerHosts    types.Set `tfsdk:"worker_hosts"`
	WorkerHostsAll types.Set `tfsdk:"worker_hosts_all"`
}

// decodeHKSConfig reads config_hks into HKSConfigModel. The schema's value
// type is the generated ConfigHksValue; it is read through its object value
// so that the models above stay the working representation.
func decodeHKSConfig(ctx context.Context, value ConfigHksValue) (HKSConfigModel, diag.Diagnostics) {
	var config HKSConfigModel

	object, diags := value.ToObjectValue(ctx)
	if diags.HasError() {
		return config, diags
	}

	diags.Append(object.As(ctx, &config, basetypes.ObjectAsOptions{})...)

	return config, diags
}

// configHksValue converts an object of config_hks's type back into the
// generated value type the state holds.
func configHksValue(ctx context.Context, object types.Object) (ConfigHksValue, diag.Diagnostics) {
	return NewConfigHksValue(object.AttributeTypes(ctx), object.Attributes())
}

func decodeHKSManual(ctx context.Context, value types.Object) (HKSManualModel, diag.Diagnostics) {
	var manual HKSManualModel

	diags := value.As(ctx, &manual, basetypes.ObjectAsOptions{})

	return manual, diags
}

// usesHKS reports whether the cluster is configured with config_hks.
func usesHKS(model ClusterModel) bool {
	return !model.ConfigHks.IsNull() && !model.ConfigHks.IsUnknown()
}

// usesHKSManual reports whether the cluster is an HKS cluster on existing machines.
func usesHKSManual(ctx context.Context, model ClusterModel) bool {
	if !usesHKS(model) {
		return false
	}

	config, diags := decodeHKSConfig(ctx, model.ConfigHks)

	return !diags.HasError() && !config.Manual.IsNull() && !config.Manual.IsUnknown()
}

// ---------------------------------------------------------------------------
// Plan modification
// ---------------------------------------------------------------------------
//
// The config_hks schema is generated (schema_gen.go) from
// specs/resources/cluster/config.yaml; the plan modifier and the validator it
// names live here.

// hksConfigRequiresReplace replaces the cluster on any config_hks change
// except manual.worker_hosts, which Update reconciles in place.
func hksConfigRequiresReplace() planmodifier.Object {
	description := "Any change to config_hks other than manual.worker_hosts replaces the cluster."

	return objectplanmodifier.RequiresReplaceIf(
		func(ctx context.Context, req planmodifier.ObjectRequest, resp *objectplanmodifier.RequiresReplaceIfFuncResponse) {
			if req.StateValue.IsNull() || req.PlanValue.IsUnknown() {
				resp.RequiresReplace = !req.StateValue.Equal(req.PlanValue)

				return
			}

			resp.RequiresReplace = !withoutHKSWorkerHosts(ctx, req.StateValue).
				Equal(withoutHKSWorkerHosts(ctx, req.PlanValue))
		},
		description,
		description,
	)
}

// withoutHKSWorkerHosts clears manual.worker_hosts and the computed
// manual.worker_hosts_all so the remaining settings can be compared on their
// own.
func withoutHKSWorkerHosts(ctx context.Context, value types.Object) attr.Value {
	if value.IsNull() || value.IsUnknown() {
		return value
	}

	attributes := value.Attributes()
	manual, ok := attributes["manual"].(basetypes.ObjectValue)
	if !ok || manual.IsNull() || manual.IsUnknown() {
		return value
	}

	manualAttributes := manual.Attributes()
	manualAttributes["worker_hosts"] = types.SetNull(types.StringType)
	manualAttributes["worker_hosts_all"] = types.SetNull(types.StringType)

	stripped, diags := types.ObjectValue(manual.AttributeTypes(ctx), manualAttributes)
	if diags.HasError() {
		return value
	}

	attributes["manual"] = stripped

	result, diags := types.ObjectValue(value.AttributeTypes(ctx), attributes)
	if diags.HasError() {
		return value
	}

	return result
}

// networkAddressValidator accepts a single IP address (or CIDR) literal. It
// never resolves hostnames, and rejects zone identifiers and lists.
type networkAddressValidator struct {
	cidr bool
}

func (v networkAddressValidator) Description(_ context.Context) string {
	if v.cidr {
		return "Value must be a valid CIDR."
	}

	return "Value must be a valid IP address without a zone identifier."
}

func (v networkAddressValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v networkAddressValidator) ValidateString(
	ctx context.Context,
	req validator.StringRequest,
	resp *validator.StringResponse,
) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	var err error

	if v.cidr {
		_, err = netip.ParsePrefix(req.ConfigValue.ValueString())
	} else {
		var address netip.Addr

		address, err = netip.ParseAddr(req.ConfigValue.ValueString())
		if err == nil && address.Zone() != "" {
			err = errors.New("zone identifiers are not supported")
		}
	}
	if err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid network address", v.Description(ctx))
	}
}

// ---------------------------------------------------------------------------
// Layout
// ---------------------------------------------------------------------------

// hksLayout is what an HKS cluster layout prescribes. A layout lists one
// compute-server set per node; a set without dynamicCount has a fixed count.
// The single-master layouts have one fixed master set, the HA layouts three,
// and every Manual layout has one dynamic worker set.
//
// masters and workers are the layout's node counts, which is what Morpheus
// holds a cluster to: its form renders that many host fields, since 9.0 the
// API refuses a create with fewer, and it refuses to remove a worker from a
// cluster that has no more than the layout's count. A set's minNodeCount is
// not consulted for a Manual layout.
type hksLayout struct {
	name               string
	groupType          string
	provisionType      string
	masters            int64
	mastersFixed       bool
	workers            int64
	workerServerTypeID int64
	offlineSupported   bool
	takesLoadBalancer  bool
}

func hksLayoutFromAPI(layout *sdk.GetClusterLayout200ResponseLayout) hksLayout {
	result := hksLayout{mastersFixed: true}

	if layout.Name != nil {
		result.name = *layout.Name
	}
	if layout.GroupType != nil && layout.GroupType.Code != nil {
		result.groupType = *layout.GroupType.Code
	}
	if layout.ProvisionType != nil && layout.ProvisionType.Code != nil {
		result.provisionType = *layout.ProvisionType.Code
	}

	result.offlineSupported = layout.OfflineSupported != nil && *layout.OfflineSupported

	for _, option := range layout.OptionTypes {
		if option.FieldName != nil && *option.FieldName == hksLoadBalancerOption {
			result.takesLoadBalancer = true
		}
	}

	for _, set := range layout.ComputeServers {
		if set.NodeType == nil {
			continue
		}

		count := int64(1)
		if set.NodeCount != nil {
			count = *set.NodeCount
		}
		dynamic := set.DynamicCount != nil && *set.DynamicCount

		switch *set.NodeType {
		case hksNodeTypeMaster:
			if dynamic {
				result.mastersFixed = false
			}
			result.masters += count
		case hksNodeTypeWorker:
			result.workers += count
			if result.workerServerTypeID == 0 && set.ComputeServerType != nil && set.ComputeServerType.Id != nil {
				result.workerServerTypeID = *set.ComputeServerType.Id
			}
		}
	}

	return result
}

func fetchHKSLayout(ctx context.Context, client *sdk.APIClient, layoutID int64) (hksLayout, error) {
	resp, hresp, err := client.ClusterLayoutsAPI.GetClusterLayout(ctx, layoutID).Execute()
	if err := errfmt.CheckResponse(err, hresp); err != nil {
		return hksLayout{}, fmt.Errorf("cluster layout %d: %w", layoutID, err)
	}
	if resp == nil || resp.Layout == nil {
		return hksLayout{}, fmt.Errorf("cluster layout %d: Morpheus returned an empty layout", layoutID)
	}

	return hksLayoutFromAPI(resp.Layout), nil
}

// ---------------------------------------------------------------------------
// Validation
// ---------------------------------------------------------------------------

// validateHKSConfig runs the checks that need no API call. checkAuth is only
// set when validating the configuration: a plan never carries the write-only
// SSH password.
func validateHKSConfig(ctx context.Context, model ClusterModel, checkAuth bool) diag.Diagnostics {
	if !usesHKS(model) {
		return nil
	}

	config, diags := decodeHKSConfig(ctx, model.ConfigHks)
	if diags.HasError() || config.Manual.IsNull() || config.Manual.IsUnknown() {
		return diags
	}

	manual, manualDiags := decodeHKSManual(ctx, config.Manual)
	diags.Append(manualDiags...)
	if diags.HasError() {
		return diags
	}

	diags.Append(validateHKSHostAddresses(ctx, manual)...)
	diags.Append(validateHKSManualServer(model.Server, checkAuth)...)

	return diags
}

// validateHKSHostAddresses rejects a machine listed as both master and
// worker. Canonical addresses are compared, so alternative IPv6 spellings of
// the same address are caught too.
func validateHKSHostAddresses(ctx context.Context, manual HKSManualModel) diag.Diagnostics {
	var diags diag.Diagnostics

	seen := make(map[netip.Addr]path.Path)
	for _, hosts := range []struct {
		path  path.Path
		value types.Set
	}{
		{hksManualMasterHostsPath, manual.MasterHosts},
		{hksManualWorkerHostsPath, manual.WorkerHosts},
	} {
		addresses, setDiags := hostSet(ctx, hosts.value)
		diags.Append(setDiags...)

		for address := range addresses {
			if previous, exists := seen[address]; exists {
				diags.AddAttributeError(hosts.path, "Duplicate host address",
					fmt.Sprintf("Host %s is already listed in %s. Each host must have exactly one role.", address, previous))
			}
			seen[address] = hosts.path
		}
	}

	return diags
}

// validateHKSManualServer checks the server block settings a Manual layout
// needs to reach the machines over SSH.
func validateHKSManualServer(server ServerValue, checkAuth bool) diag.Diagnostics {
	var diags diag.Diagnostics

	if server.IsNull() {
		diags.AddAttributeError(serverPath, "Missing server settings",
			"config_hks.manual needs server.service_plan_id, server.ssh_username, and SSH authentication.")

		return diags
	}
	if server.IsUnknown() {
		return diags
	}

	if !server.SshHosts.IsNull() {
		diags.AddAttributeError(serverPath.AtName("ssh_hosts"), "HKS uses role-specific host lists",
			"Use config_hks.manual.master_hosts and worker_hosts instead of server.ssh_hosts.")
	}
	if !server.ServicePlanId.IsUnknown() && (server.ServicePlanId.IsNull() || server.ServicePlanId.ValueInt64() < 1) {
		diags.AddAttributeError(serverPath.AtName("service_plan_id"), "Missing service plan",
			"server.service_plan_id must be the ID of a Manual service plan for an HKS cluster.")
	}
	if !server.SshUsername.IsUnknown() && (server.SshUsername.IsNull() || server.SshUsername.ValueString() == "") {
		diags.AddAttributeError(serverPath.AtName("ssh_username"), "Missing SSH username",
			"server.ssh_username is required for an HKS cluster.")
	}
	if !server.SshPort.IsNull() && !server.SshPort.IsUnknown() &&
		(server.SshPort.ValueInt64() < 1 || server.SshPort.ValueInt64() > 65535) {
		diags.AddAttributeError(serverPath.AtName("ssh_port"), "Invalid SSH port", "Use a port between 1 and 65535.")
	}
	for name, value := range map[string]types.String{
		"management_net_interface": server.ManagementNetInterface,
		"data_device":              server.DataDevice,
	} {
		if !value.IsNull() && !value.IsUnknown() && value.ValueString() == "" {
			diags.AddAttributeError(serverPath.AtName(name), "Empty HKS server setting",
				"Omit server."+name+" to use the HKS default, or supply a non-empty value.")
		}
	}
	if !server.Visibility.IsNull() && !server.Visibility.IsUnknown() &&
		server.Visibility.ValueString() != "private" && server.Visibility.ValueString() != "public" {
		diags.AddAttributeError(serverPath.AtName("visibility"), "Invalid visibility",
			"For an HKS cluster, server.visibility must be private or public.")
	}
	if checkAuth {
		diags.Append(validateHKSSSHAuth(server)...)
	}

	return diags
}

// validateHKSSSHAuth requires an SSH key pair or password. Morpheus uses the
// same credentials for every host.
func validateHKSSSHAuth(server ServerValue) diag.Diagnostics {
	var diags diag.Diagnostics

	if server.SshKeyPairId.IsUnknown() || server.SshPasswordWo.IsUnknown() {
		return diags
	}
	if !server.SshKeyPairId.IsNull() && server.SshKeyPairId.ValueInt64() < 1 {
		diags.AddAttributeError(serverPath.AtName("ssh_key_pair_id"), "Invalid SSH key pair",
			"server.ssh_key_pair_id must be a positive ID.")
	}
	if server.SshKeyPairId.IsNull() && (server.SshPasswordWo.IsNull() || server.SshPasswordWo.ValueString() == "") {
		diags.AddAttributeError(serverPath, "Missing SSH authentication",
			"Set server.ssh_key_pair_id or server.ssh_password_wo for an HKS cluster.")
	}

	return diags
}

// validateHKSLayout checks the configuration against what the selected layout
// prescribes: a Manual Kubernetes layout, its node counts, and the options it
// offers (API load balancer, image server).
func validateHKSLayout(ctx context.Context, layout hksLayout, config HKSConfigModel) diag.Diagnostics {
	var diags diag.Diagnostics

	layoutPath := path.Root("layout_id")

	if layout.groupType != clusterTypeCodeKubernetes {
		diags.AddAttributeError(layoutPath, "Layout is not an HKS layout",
			fmt.Sprintf("Layout %q is not a Kubernetes cluster layout and cannot be used with config_hks.", layout.name))

		return diags
	}
	if layout.provisionType != provisionTypeManual {
		diags.AddAttributeError(layoutPath, "Layout is not a Manual layout",
			fmt.Sprintf("Layout %q uses provision type %q. config_hks.manual installs onto existing machines and "+
				"requires a layout with the Manual provision type.", layout.name, layout.provisionType))

		return diags
	}

	if !config.LoadBalancer.IsUnknown() {
		switch {
		case layout.takesLoadBalancer && config.LoadBalancer.IsNull():
			diags.AddAttributeError(hksLoadBalancerPath, "Missing API load balancer",
				fmt.Sprintf("Layout %q takes an API load balancer; config_hks.load_balancer is required.", layout.name))
		case !layout.takesLoadBalancer && !config.LoadBalancer.IsNull():
			diags.AddAttributeError(hksLoadBalancerPath, "Layout takes no API load balancer",
				fmt.Sprintf("Layout %q takes no API load balancer; remove config_hks.load_balancer.", layout.name))
		}
	}

	if !layout.offlineSupported && config.ImageServerEnabled.ValueBool() {
		diags.AddAttributeError(hksImageServerPath, "Layout does not support an image server",
			fmt.Sprintf("Layout %q does not support offline installation; image_server_enabled is only allowed "+
				"on the HKS Hybrid layouts.", layout.name))
	}

	if config.Manual.IsNull() || config.Manual.IsUnknown() {
		return diags
	}

	manual, manualDiags := decodeHKSManual(ctx, config.Manual)
	diags.Append(manualDiags...)
	if diags.HasError() {
		return diags
	}

	if !manual.MasterHosts.IsUnknown() {
		masters := int64(len(manual.MasterHosts.Elements()))

		switch {
		case layout.mastersFixed && masters != layout.masters:
			diags.AddAttributeError(hksManualMasterHostsPath, "Wrong number of master hosts",
				fmt.Sprintf("Layout %q requires exactly %d master host(s); %d configured.",
					layout.name, layout.masters, masters))
		case !layout.mastersFixed && masters < layout.masters:
			diags.AddAttributeError(hksManualMasterHostsPath, "Not enough master hosts",
				fmt.Sprintf("Layout %q requires at least %d master host(s); %d configured.",
					layout.name, layout.masters, masters))
		}
	}

	if !manual.WorkerHosts.IsUnknown() {
		workers := int64(len(manual.WorkerHosts.Elements()))
		minimum := max(layout.workers, 1)

		if workers < minimum {
			diags.AddAttributeError(hksManualWorkerHostsPath, "Not enough worker hosts",
				fmt.Sprintf("Layout %q requires at least %d worker host(s); %d configured. "+
					"Morpheus creates a cluster with the layout's worker count and does not remove a worker below it.",
					layout.name, minimum, workers))
		}
	}

	return diags
}

// validateHKSServicePlan rejects a service plan whose provision type is not
// Manual. A plan ID alone does not reveal its provision type.
func validateHKSServicePlan(ctx context.Context, client *sdk.APIClient, server ServerValue) diag.Diagnostics {
	var diags diag.Diagnostics

	planPath := serverPath.AtName("service_plan_id")
	id := server.ServicePlanId.ValueInt64()

	result, hresp, err := client.ServicePlansAPI.GetServicePlans(ctx, id).Execute()
	if err := errfmt.CheckResponse(err, hresp); err != nil {
		diags.AddAttributeError(planPath, "Cannot read service plan", err.Error())

		return diags
	}
	if result == nil || result.ServicePlan == nil || result.ServicePlan.ProvisionType == nil ||
		result.ServicePlan.ProvisionType.Code == nil {
		diags.AddAttributeError(planPath, "Cannot read service plan",
			fmt.Sprintf("Service plan %d did not return a provision type.", id))

		return diags
	}
	if code := *result.ServicePlan.ProvisionType.Code; code != provisionTypeManual {
		diags.AddAttributeError(planPath, "Invalid HKS service plan",
			fmt.Sprintf("Service plan %d uses provision type %q. config_hks.manual requires a Manual service plan.",
				id, code))
	}

	return diags
}

// validateHKSPlan checks the planned config_hks against its layout, so a
// wrong node count or option fails at plan time rather than mid-create. It
// only calls the API when the cluster is new or its HKS settings changed, and
// skips the check when the layout cannot be read yet.
func (r *Resource) validateHKSPlan(
	ctx context.Context,
	req resource.ModifyPlanRequest,
	resp *resource.ModifyPlanResponse,
) {
	if req.Plan.Raw.IsNull() {
		return
	}

	var plan ClusterModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || !usesHKS(plan) || plan.LayoutId.IsNull() || plan.LayoutId.IsUnknown() {
		return
	}

	if !req.State.Raw.IsNull() {
		var state ClusterModel

		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		if resp.Diagnostics.HasError() {
			return
		}
		if plan.ConfigHks.Equal(state.ConfigHks) && plan.LayoutId.Equal(state.LayoutId) {
			return
		}
	}

	config, diags := decodeHKSConfig(ctx, plan.ConfigHks)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	client, err := r.NewClient(ctx)
	if err != nil {
		// The provider may not be configured during validation-only runs.
		tflog.Warn(ctx, "skipping HKS layout validation: no client", map[string]any{"reason": err.Error()})

		return
	}

	layout, err := fetchHKSLayout(ctx, client, plan.LayoutId.ValueInt64())
	if err != nil {
		tflog.Warn(ctx, "skipping HKS layout validation: layout unavailable", map[string]any{
			"layout_id": plan.LayoutId.ValueInt64(),
			"reason":    err.Error(),
		})

		return
	}

	resp.Diagnostics.Append(validateHKSLayout(ctx, layout, config)...)
}

// ---------------------------------------------------------------------------
// Create
// ---------------------------------------------------------------------------

// buildHKSCreateRequest validates the cluster against its layout and service
// plan, then adds the HKS parts to the create request. It runs before
// anything is provisioned, and unlike planning, an unreadable layout fails.
func buildHKSCreateRequest(
	ctx context.Context,
	client *sdk.APIClient,
	plan ClusterModel,
	cluster *sdk.AddClusterRequestCluster,
) diag.Diagnostics {
	config, diags := decodeHKSConfig(ctx, plan.ConfigHks)
	if diags.HasError() {
		return diags
	}

	layout, err := fetchHKSLayout(ctx, client, plan.LayoutId.ValueInt64())
	if err != nil {
		diags.AddAttributeError(path.Root("layout_id"), "Cannot read cluster layout", err.Error())

		return diags
	}

	diags.Append(validateHKSLayout(ctx, layout, config)...)
	diags.Append(validateHKSServicePlan(ctx, client, plan.Server)...)
	if diags.HasError() {
		return diags
	}

	diags.Append(addHKSToCreateRequest(ctx, plan, config, layout, cluster)...)

	return diags
}

// addHKSToCreateRequest sets the cluster type, the Kubernetes settings, the
// API load balancer, and the existing hosts on the create request.
func addHKSToCreateRequest(
	ctx context.Context,
	plan ClusterModel,
	config HKSConfigModel,
	layout hksLayout,
	cluster *sdk.AddClusterRequestCluster,
) diag.Diagnostics {
	var diags diag.Diagnostics

	clusterType := clusterTypeCodeKubernetes
	cluster.Type = sdk.AddClusterRequestClusterType{String: &clusterType}
	cluster.Server.Config = buildHKSServerConfig(config, layout)

	diags.Append(buildHKSLoadBalancer(ctx, config.LoadBalancer, cluster)...)
	diags.Append(buildHKSManualServer(ctx, plan.Server, config.Manual, &cluster.Server)...)

	return diags
}

// buildHKSServerConfig maps the Kubernetes settings to server.config, the
// spec's "Configuration for HKS cluster servers" variant.
func buildHKSServerConfig(config HKSConfigModel, layout hksLayout) sdk.AddClusterRequestClusterServerConfig {
	cfg := sdkfuncs.NewHksClusterServerConfig()
	cfg.PodCidr = config.PodCidr.ValueStringPointer()
	cfg.ServiceCidr = config.ServiceCidr.ValueStringPointer()
	if !config.CreateUser.IsNull() {
		cfg.CreateUser = config.CreateUser.ValueBoolPointer()
	} else {
		// Unset is sent as an explicit null, as the Morpheus UI does; the
		// typed field would omit it.
		cfg.AdditionalProperties = map[string]any{"createUser": nil}
	}
	if !config.ClusterRepoAccountId.IsNull() {
		cfg.DefaultRepoAccount = *sdk.NewNullableInt64(config.ClusterRepoAccountId.ValueInt64Pointer())
	}
	// Only layouts that support offline installation offer the image server.
	if layout.offlineSupported {
		cfg.ImageServer = sdk.PtrString(onOff(config.ImageServerEnabled.ValueBool()))
	}

	cfgAnyOf := sdkfuncs.NewHksClusterServerConfigAsAnyOf(cfg)

	return sdk.AddClusterRequestClusterServerConfig{AddClusterRequestClusterServerConfigAnyOf: &cfgAnyOf}
}

// buildHKSLoadBalancer adds the Kubernetes API load balancer, when configured.
func buildHKSLoadBalancer(
	ctx context.Context,
	value types.Object,
	cluster *sdk.AddClusterRequestCluster,
) diag.Diagnostics {
	if value.IsNull() || value.IsUnknown() {
		return nil
	}

	var lb HKSLoadBalancerModel

	diags := value.As(ctx, &lb, basetypes.ObjectAsOptions{})
	if diags.HasError() {
		return diags
	}

	// Morpheus reads the load balancer from loadBalancerId: an existing load
	// balancer's id, or a built-in type id (kube-vip is -4), for which it
	// creates a load balancer of that type with the cluster. The virtual
	// server's port is vipPort; port is only the key the entry is matched on
	// and the default for backendPort.
	typeID, err := strconv.ParseInt(lb.TypeId.ValueString(), 10, 64)
	if err != nil {
		diags.AddAttributeError(hksLoadBalancerPath.AtName("type_id"), "Invalid load balancer type ID",
			fmt.Sprintf("%q is not a Morpheus load balancer type ID (an integer).", lb.TypeId.ValueString()))

		return diags
	}
	objectID := typeID
	if !lb.LoadBalancerId.IsNull() {
		objectID = lb.LoadBalancerId.ValueInt64()
	}

	cluster.LbInstances = []sdk.AddClusterRequestClusterLbInstancesInner{
		{
			Enabled:         sdk.PtrBool(true),
			LoadBalancerId:  sdk.PtrInt64(objectID),
			InstanceId:      sdk.PtrInt64(-1),
			VipPort:         sdk.PtrInt32(hksAPIPort),
			Port:            sdk.PtrInt32(hksAPIPort),
			BackendPort:     sdk.PtrInt32(hksAPIPort),
			VipProtocol:     sdk.PtrString("tcp"),
			VipAddress:      lb.VipAddress.ValueStringPointer(),
			VipPool:         lb.VipPoolId.ValueInt64Pointer(),
			VipShared:       sdk.PtrBool(false),
			ExternalAddress: sdk.PtrBool(false),
		},
	}

	return diags
}

// buildHKSManualServer adds the existing hosts and the server options a
// Manual layout expects.
func buildHKSManualServer(
	ctx context.Context,
	plan ServerValue,
	value types.Object,
	server *sdk.AddClusterRequestClusterServer,
) diag.Diagnostics {
	manual, diags := decodeHKSManual(ctx, value)
	if diags.HasError() {
		return diags
	}

	var masters, workers []string

	diags.Append(manual.MasterHosts.ElementsAs(ctx, &masters, false)...)
	diags.Append(manual.WorkerHosts.ElementsAs(ctx, &workers, false)...)
	if diags.HasError() {
		return diags
	}

	server.SshMasterHosts = commaSeparatedHosts(masters)
	server.SshWorkerHosts = commaSeparatedHosts(workers)

	if plan.SshPort.IsNull() {
		port := hksDefaultSSHPort
		server.SshPort = &port
	}
	if plan.DataDevice.IsNull() {
		device := hksDefaultDataDevice
		server.DataDevice = &device
	}
	if plan.ManagementNetInterface.IsNull() {
		server.Network = &sdk.AddClusterRequestClusterServerNetwork{Name: hksDefaultNetworkInterface}
	}
	if server.AdditionalProperties == nil {
		server.AdditionalProperties = make(map[string]any)
	}

	// The disk options are sent explicitly for a Manual layout, unset
	// meaning off; the shared server mapping sends lvmEnabled only when set.
	server.LvmEnabled = sdk.PtrString(onOff(plan.LvmEnabled.ValueBool()))
	server.SoftwareRaid = sdk.PtrBool(plan.SoftwareRaidEnabled.ValueBool())

	// Send the fields the Morpheus UI sends empty for a Manual layout. They
	// go as additional properties because the typed fields omit a nil value
	// rather than sending an explicit null.
	if plan.Name.IsNull() {
		server.AdditionalProperties["name"] = nil
	}
	if plan.NetworkInterfaces.IsNull() {
		server.AdditionalProperties["networkInterfaces"] = nil
	}
	if plan.SecurityGroups.IsNull() {
		server.AdditionalProperties["securityGroups"] = []string{}
	}
	if plan.NetworkDomain.IsNull() {
		server.AdditionalProperties["networkDomain"] = nil
	}
	if plan.Hostname.IsNull() {
		server.AdditionalProperties["hostname"] = nil
	}

	return diags
}

// checkHKSCreateReady reports whether a new HKS cluster is fully provisioned.
// A Manual cluster reports "ok" before any node is installed, so it also
// waits for every node to be provisioned and every worker to be ready.
func checkHKSCreateReady(
	ctx context.Context,
	client *sdk.APIClient,
	id int64,
	plan ClusterModel,
	cluster *sdk.GetCluster200ResponseCluster,
) error {
	status := *cluster.Status
	if status == "error" || slices.Contains(CreateErrorStatuses, status) {
		message := ""
		if cluster.StatusMessage.Get() != nil {
			message = ": " + *cluster.StatusMessage.Get()
		}

		return backoff.Permanent(fmt.Errorf("cluster %d: provisioning failed with status %s%s", id, status, message))
	}
	if status != clusterStatusOk && status != clusterStatusRunning {
		return fmt.Errorf("cluster %d: status is %s", id, status)
	}

	config, diags := decodeHKSConfig(ctx, plan.ConfigHks)
	if diags.HasError() {
		return backoff.Permanent(fmt.Errorf("decode HKS configuration: %v", diags))
	}
	manual, diags := decodeHKSManual(ctx, config.Manual)
	if diags.HasError() {
		return backoff.Permanent(fmt.Errorf("decode HKS manual configuration: %v", diags))
	}

	nodes := len(manual.MasterHosts.Elements()) + len(manual.WorkerHosts.Elements())
	if cluster.ProvisionComplete == nil || !*cluster.ProvisionComplete || len(cluster.Servers) < nodes {
		return fmt.Errorf("cluster %d: waiting for node provisioning to complete", id)
	}

	workers, err := listHKSWorkers(ctx, client, id)
	if err != nil {
		return err
	}

	hosts, diags := hostSet(ctx, manual.WorkerHosts)
	if diags.HasError() {
		return backoff.Permanent(fmt.Errorf("decode HKS worker hosts: %v", diags))
	}

	for address := range hosts {
		if err := hksWorkerReady(findHKSWorker(workers, address)); err != nil {
			return fmt.Errorf("cluster %d: worker %s: %w", id, address, err)
		}
	}

	return nil
}

// hksDeleteRequest keeps the machines of a manual cluster: they existed
// before the cluster and are not Terraform's to remove.
func hksDeleteRequest(req sdk.ApiDeleteClusterRequest) sdk.ApiDeleteClusterRequest {
	return req.RemoveInstances("off").RemoveResources("off").
		PreserveVolumes("on").ReleaseFloatingIps("off")
}

func commaSeparatedHosts(hosts []string) *string {
	// Sets have no order; keep the request deterministic.
	sort.Strings(hosts)
	value := strings.Join(hosts, ",")

	return &value
}

func onOff(value bool) string {
	if value {
		return "on"
	}

	return "off"
}

// ---------------------------------------------------------------------------
// Read
// ---------------------------------------------------------------------------

// readHKSConfig returns config_hks for state. The bootstrap settings replace
// the cluster when changed, so they are carried from the plan. The worker
// hosts are read from Morpheus: a configured worker removed outside Terraform
// drops out and shows as drift; one added outside Terraform is reported and
// listed in worker_hosts_all, and recorded in worker_hosts -- so that the plan
// shows its removal -- only on a refresh with remove_unmanaged_nodes set.
func readHKSConfig(
	ctx context.Context,
	client *sdk.APIClient,
	id int64,
	plan ClusterModel,
	refresh bool,
) (ConfigHksValue, diag.Diagnostics) {
	if !usesHKSManual(ctx, plan) {
		return plan.ConfigHks, nil
	}

	config, diags := decodeHKSConfig(ctx, plan.ConfigHks)
	if diags.HasError() {
		return plan.ConfigHks, diags
	}
	manual, manualDiags := decodeHKSManual(ctx, config.Manual)
	diags.Append(manualDiags...)
	if diags.HasError() {
		return plan.ConfigHks, diags
	}

	// Only a refresh may record the appliance's workers over the configured
	// ones (as drift); after an apply worker_hosts must be what was planned.
	authoritative := refresh && plan.RemoveUnmanagedNodes.ValueBool()
	managed, all, unmanaged, ok := readHKSWorkerHosts(ctx, client, id, manual.WorkerHosts, authoritative)
	if !ok {
		if refresh {
			// The prior state is kept as it was.
			return plan.ConfigHks, diags
		}
		// After an apply the plan carries the computed worker_hosts_all as
		// unknown, which cannot be written to state. Record the configured
		// workers for both until the next refresh reads the appliance's list.
		managed, all, unmanaged = manual.WorkerHosts, manual.WorkerHosts, nil
		diags.AddAttributeWarning(hksManualWorkerHostsPath, "Cluster workers could not be read after the apply",
			fmt.Sprintf("Cluster %d: the worker list could not be read, so worker_hosts_all is recorded as the "+
				"configured worker_hosts. The next refresh reads the appliance's workers.", id))
	}

	manual.WorkerHosts = managed
	manual.WorkerHostsAll = all
	if len(unmanaged) > 0 {
		diags.AddAttributeWarning(hksManualWorkerHostsPath, "Workers outside the configuration",
			fmt.Sprintf("Cluster %d has %d worker(s) that are not in config_hks.manual.worker_hosts: %s. "+
				"They are left in place and listed in worker_hosts_all. Add them to worker_hosts to manage them, "+
				"or set remove_unmanaged_nodes = true to have the next apply drain and remove them.",
				id, len(unmanaged), strings.Join(unmanaged, ", ")))
	}

	manualValue, manualDiags := types.ObjectValueFrom(ctx, config.Manual.AttributeTypes(ctx), manual)
	diags.Append(manualDiags...)
	if diags.HasError() {
		return plan.ConfigHks, diags
	}

	config.Manual = manualValue

	updated, configDiags := types.ObjectValueFrom(ctx, ConfigHksValue{}.AttributeTypes(ctx), config)
	diags.Append(configDiags...)
	if diags.HasError() {
		return plan.ConfigHks, diags
	}

	value, valueDiags := configHksValue(ctx, updated)
	diags.Append(valueDiags...)
	if diags.HasError() {
		return plan.ConfigHks, diags
	}

	return value, diags
}

// readHKSWorkerHosts reads the cluster's workers from Morpheus and returns
// the worker_hosts to record (managed), every worker's address (all) and the
// addresses of the workers that are not in prior (unmanaged), keeping the
// configured spelling of the addresses that match.
//
// managed is prior's hosts that the appliance still has, so a configured host
// that is gone shows as drift and is re-added, and a worker Terraform never
// configured stays out of worker_hosts and out of the next apply's removals.
// With authoritative set (remove_unmanaged_nodes), managed is every worker,
// so an unconfigured one shows in the plan as a removal. When the workers
// cannot be read, the prior value is kept and ok is false.
func readHKSWorkerHosts(
	ctx context.Context,
	client *sdk.APIClient,
	clusterID int64,
	prior types.Set,
	authoritative bool,
) (managed, all types.Set, unmanaged []string, ok bool) {
	none := types.SetNull(types.StringType)

	workers, err := listHKSWorkers(ctx, client, clusterID)
	if err != nil {
		tflog.Warn(ctx, "cannot read HKS workers; keeping configured worker_hosts",
			map[string]any{"cluster": clusterID, "reason": err.Error()})

		return prior, none, nil, false
	}

	priorHosts, diags := hostSet(ctx, prior)
	if diags.HasError() {
		return prior, none, nil, false
	}

	allValues := make([]attr.Value, 0, len(workers))
	managedValues := make([]attr.Value, 0, len(workers))
	seen := make(map[netip.Addr]bool)

	for _, worker := range workers {
		addresses := workerAddresses(worker)
		if len(addresses) == 0 {
			continue
		}

		value, configured := addresses[0].String(), false
		for _, address := range addresses {
			if spelling, ok := priorHosts[address]; ok {
				value, configured = spelling, true

				break
			}
		}

		key, _ := parseHostAddress(value)
		if seen[key] {
			continue
		}
		seen[key] = true

		allValues = append(allValues, types.StringValue(value))
		if configured || authoritative {
			managedValues = append(managedValues, types.StringValue(value))
		} else {
			unmanaged = append(unmanaged, value)
		}
	}

	all, diags = types.SetValue(types.StringType, allValues)
	if diags.HasError() {
		return prior, none, nil, false
	}

	managed, diags = types.SetValue(types.StringType, managedValues)
	if diags.HasError() {
		return prior, none, nil, false
	}

	sort.Strings(unmanaged)

	return managed, all, unmanaged, true
}

// ---------------------------------------------------------------------------
// Workers: in-place scale up and down
// ---------------------------------------------------------------------------

type hksWorker = sdk.ListClusterWorkers200ResponseAllOfWorkersInner

// listHKSWorkers lists the cluster's workers.
func listHKSWorkers(ctx context.Context, client *sdk.APIClient, clusterID int64) ([]hksWorker, error) {
	resp, hresp, err := client.ClustersAPI.ListClusterWorkers(ctx, clusterID).Execute()
	if err := errfmt.CheckResponse(err, hresp); err != nil {
		return nil, fmt.Errorf("cluster %d: list workers: %w", clusterID, err)
	}
	if resp == nil {
		return nil, fmt.Errorf("cluster %d: list workers: Morpheus returned an empty response", clusterID)
	}

	return resp.Workers, nil
}

// hksWorkerReady returns nil once a worker is ready, a permanent error once
// it has failed, and a retryable error while it is still on its way.
func hksWorkerReady(worker *hksWorker) error {
	if worker == nil || worker.Status == nil {
		return errors.New("not yet registered")
	}

	status := *worker.Status
	if slices.Contains(hksWorkerFailedStatuses, status) {
		return backoff.Permanent(fmt.Errorf("reached status %s; inspect the worker's provisioning history in Morpheus", status))
	}
	if !slices.Contains(hksWorkerReadyStatuses, status) {
		return fmt.Errorf("not ready (status %s)", status)
	}

	return nil
}

func parseHostAddress(value string) (netip.Addr, bool) {
	address, err := netip.ParseAddr(strings.TrimSpace(value))
	if err != nil {
		return netip.Addr{}, false
	}

	return address.Unmap(), true
}

// workerAddresses are the addresses Morpheus records for a worker: the SSH
// host the user supplied, then its internal and external IPs.
func workerAddresses(worker hksWorker) []netip.Addr {
	var addresses []netip.Addr

	for _, value := range []*string{worker.SshHost, worker.InternalIp, worker.ExternalIp} {
		if value == nil {
			continue
		}
		if address, ok := parseHostAddress(*value); ok {
			addresses = append(addresses, address)
		}
	}

	return addresses
}

func findHKSWorker(workers []hksWorker, address netip.Addr) *hksWorker {
	for i := range workers {
		if slices.Contains(workerAddresses(workers[i]), address) {
			return &workers[i]
		}
	}

	return nil
}

// hostSet maps each address in the set to its configured spelling.
func hostSet(ctx context.Context, value types.Set) (map[netip.Addr]string, diag.Diagnostics) {
	hosts := make(map[netip.Addr]string)
	if value.IsNull() || value.IsUnknown() {
		return hosts, nil
	}

	var values []string

	diags := value.ElementsAs(ctx, &values, false)
	for _, host := range values {
		if address, ok := parseHostAddress(host); ok {
			hosts[address] = host
		}
	}

	return hosts, diags
}

func sortedAddresses(hosts map[netip.Addr]string) []netip.Addr {
	addresses := make([]netip.Addr, 0, len(hosts))
	for address := range hosts {
		addresses = append(addresses, address)
	}

	sort.Slice(addresses, func(i, j int) bool { return addresses[i].Less(addresses[j]) })

	return addresses
}

// nextWorkerName follows Morpheus's naming of the original workers,
// "<cluster>-worker-N", continuing after the highest existing index.
func nextWorkerName(clusterName string, workers []hksWorker, offset int) string {
	prefix := clusterName + "-worker-"
	highest := 0

	for _, worker := range workers {
		if worker.Name == nil || !strings.HasPrefix(*worker.Name, prefix) {
			continue
		}
		if index, err := strconv.Atoi(strings.TrimPrefix(*worker.Name, prefix)); err == nil && index > highest {
			highest = index
		}
	}

	return prefix + strconv.Itoa(highest+1+offset)
}

// workerName names a worker for a message, by its name or ID.
func workerName(worker *hksWorker) string {
	switch {
	case worker == nil:
		return "unknown"
	case worker.Name != nil && *worker.Name != "":
		return *worker.Name
	case worker.Id != nil:
		return fmt.Sprintf("server %d", *worker.Id)
	default:
		return "unnamed"
	}
}

// reconcileHKSWorkers adds and removes workers so the cluster matches
// config_hks.manual.worker_hosts.
//
// Workers are matched by IP against what Morpheus reports, so a retry after a
// partial failure resumes where it stopped: a desired host Morpheus already
// lists is waited for while it is still provisioning, and refused while it
// is in a failed state, rather than counted as present. Workers are added
// before any is removed, so capacity never drops below what stays configured.
// A worker is removed when the prior state has it and the plan does not: a
// host taken out of the configuration, or, with remove_unmanaged_nodes, a
// worker the appliance had that the configuration never listed (the read puts
// those in the prior state, so the plan shows the removal before it happens).
// Without remove_unmanaged_nodes such a worker never reaches the prior state
// and is left alone.
func reconcileHKSWorkers(
	ctx context.Context,
	client *sdk.APIClient,
	clusterID int64,
	prior, plan, config ClusterModel,
) diag.Diagnostics {
	if !usesHKSManual(ctx, plan) {
		return nil
	}

	priorHosts, desiredHosts, diags := hksWorkerHostChanges(ctx, prior, plan)
	if diags.HasError() {
		return diags
	}

	workers, err := listHKSWorkers(ctx, client, clusterID)
	if err != nil {
		diags.AddError(hksWorkerOperation, err.Error())

		return diags
	}

	var toAdd, toRemove []netip.Addr

	for _, address := range sortedAddresses(desiredHosts) {
		worker := findHKSWorker(workers, address)
		if worker == nil {
			toAdd = append(toAdd, address)

			continue
		}
		// A desired host Morpheus already lists is not necessarily a working
		// node: a previous apply's add may have ended in a failed state, and
		// one may still be provisioning. Fail on the former, wait for the latter.
		if err := hksWorkerReady(worker); err != nil {
			var permanent *backoff.PermanentError
			if errors.As(err, &permanent) {
				diags.AddAttributeError(hksManualWorkerHostsPath, "Worker is in a failed state",
					fmt.Sprintf("Cluster %d: worker %s at %s %s. Remove the failed worker in Morpheus, or take the host "+
						"out of worker_hosts, before applying again.", clusterID, workerName(worker), desiredHosts[address],
						permanent.Unwrap()))

				return diags
			}
			tflog.Info(ctx, "HKS worker already in the cluster; waiting for it", map[string]any{
				"cluster": clusterID, "host": desiredHosts[address], "status": worker.Status,
			})
			if err := waitForHKSWorker(ctx, client, clusterID, address, true, hksWorkerAddTimeout); err != nil {
				diags.AddError(hksWorkerOperation, fmt.Sprintf("cluster %d: worker %s: %s", clusterID, desiredHosts[address], err))

				return diags
			}
		}
	}
	for _, address := range sortedAddresses(priorHosts) {
		if _, keep := desiredHosts[address]; !keep && findHKSWorker(workers, address) != nil {
			toRemove = append(toRemove, address)
		}
	}

	// With the configured set authoritative, a configured host that Morpheus
	// reports under another address looks like one host to add and one to
	// remove, and the removal would drain a healthy node. Refuse to do both in
	// one apply: additions first, removals in the next.
	if plan.RemoveUnmanagedNodes.ValueBool() && len(toAdd) > 0 && len(toRemove) > 0 {
		diags.AddAttributeError(path.Root("remove_unmanaged_nodes"), "Workers to add and to remove in one apply",
			fmt.Sprintf("This apply would add %s and remove %s. With remove_unmanaged_nodes set, a configured "+
				"host that reports a different address looks like one of each, and the wrong node could be drained. "+
				"Apply the additions first and remove the others in a later apply, or check that the hosts to remove "+
				"are not the hosts to add under another address.",
				joinAddresses(toAdd), joinAddresses(toRemove)))

		return diags
	}

	if len(toAdd) > 0 {
		diags.Append(addHKSWorkers(ctx, client, clusterID, plan, config, workers, desiredHosts, toAdd)...)
		if diags.HasError() {
			return diags
		}
	}

	for _, address := range toRemove {
		diags.Append(removeHKSWorker(ctx, client, clusterID, address)...)
		if diags.HasError() {
			return diags
		}
	}

	return diags
}

// joinAddresses lists addresses for a message.
func joinAddresses(addresses []netip.Addr) string {
	values := make([]string, 0, len(addresses))
	for _, address := range addresses {
		values = append(values, address.String())
	}

	return strings.Join(values, ", ")
}

// hksWorkerHostChanges returns the prior and desired worker hosts.
func hksWorkerHostChanges(
	ctx context.Context,
	prior, plan ClusterModel,
) (priorHosts, desiredHosts map[netip.Addr]string, diags diag.Diagnostics) {
	workerHosts := func(model ClusterModel) types.Set {
		config, configDiags := decodeHKSConfig(ctx, model.ConfigHks)
		diags.Append(configDiags...)
		if configDiags.HasError() || config.Manual.IsNull() || config.Manual.IsUnknown() {
			return types.SetNull(types.StringType)
		}

		manual, manualDiags := decodeHKSManual(ctx, config.Manual)
		diags.Append(manualDiags...)

		return manual.WorkerHosts
	}

	priorHosts, setDiags := hostSet(ctx, workerHosts(prior))
	diags.Append(setDiags...)
	desiredHosts, setDiags = hostSet(ctx, workerHosts(plan))
	diags.Append(setDiags...)

	return priorHosts, desiredHosts, diags
}

func addHKSWorkers(
	ctx context.Context,
	client *sdk.APIClient,
	clusterID int64,
	plan, config ClusterModel,
	workers []hksWorker,
	desiredHosts map[netip.Addr]string,
	toAdd []netip.Addr,
) diag.Diagnostics {
	var diags diag.Diagnostics

	// The SSH password is write-only, so it is only in the configuration.
	password := config.Server.SshPasswordWo
	if plan.Server.SshKeyPairId.IsNull() && (password.IsNull() || password.IsUnknown() || password.ValueString() == "") {
		diags.AddAttributeError(serverPath.AtName("ssh_password_wo"), "Missing SSH authentication",
			"Adding a worker needs the cluster's SSH credentials. Set server.ssh_key_pair_id, or keep "+
				"server.ssh_password_wo in the configuration.")

		return diags
	}

	layout, err := fetchHKSLayout(ctx, client, plan.LayoutId.ValueInt64())
	if err != nil {
		diags.AddAttributeError(path.Root("layout_id"), "Cannot read cluster layout", err.Error())

		return diags
	}
	if layout.workerServerTypeID == 0 {
		diags.AddAttributeError(path.Root("layout_id"), hksWorkerOperation,
			fmt.Sprintf("Layout %q defines no worker server type.", layout.name))

		return diags
	}

	hksConfig, configDiags := decodeHKSConfig(ctx, plan.ConfigHks)
	diags.Append(configDiags...)
	if diags.HasError() {
		return diags
	}

	for i, address := range toAdd {
		host := desiredHosts[address]
		name := nextWorkerName(plan.Name.ValueString(), workers, i)
		request := buildHKSWorkerRequest(plan, hksConfig, password, layout.workerServerTypeID, name, host)

		tflog.Info(ctx, "adding HKS worker", map[string]any{"cluster": clusterID, "host": host})

		result, hresp, err := client.ClustersAPI.AddClusterWorker(ctx, clusterID).AddClusterWorkerRequest(request).Execute()
		if err := errfmt.CheckResponse(err, hresp); err != nil {
			diags.AddError(hksWorkerOperation, fmt.Sprintf("cluster %d: add worker %s failed. Inspect the appliance request history; "+
				"response text is withheld because it may echo SSH credentials.", clusterID, host))

			return diags
		}
		if result == nil || (result.Success != nil && !*result.Success) {
			diags.AddError(hksWorkerOperation, fmt.Sprintf("cluster %d: worker add was refused or returned an empty response. "+
				"Inspect the appliance request history; response text may contain credentials.", clusterID))

			return diags
		}

		if err := waitForHKSWorker(ctx, client, clusterID, address, true, hksWorkerAddTimeout); err != nil {
			diags.AddError(hksWorkerOperation, fmt.Sprintf("cluster %d: add worker %s: %s%s", clusterID, host, err,
				clusterFailureDetail(ctx, client, clusterID, name)))

			return diags
		}
	}

	return diags
}

// buildHKSWorkerRequest adds one existing machine as a worker, in the shape
// the Morpheus CLI sends for a Manual layout. The server options match the
// cluster's, so the new worker is set up like the original ones.
func buildHKSWorkerRequest(
	plan ClusterModel,
	config HKSConfigModel,
	password types.String,
	serverTypeID int64,
	name string,
	host string,
) sdk.AddClusterWorkerRequest {
	server := plan.Server
	serverType := int32(serverTypeID) //nolint:gosec // Morpheus server type IDs are small
	nodeCount := int64(1)

	port := hksDefaultSSHPort
	if !server.SshPort.IsNull() {
		port = server.SshPort.ValueInt64()
	}
	dataDevice := hksDefaultDataDevice
	if !server.DataDevice.IsNull() {
		dataDevice = server.DataDevice.ValueString()
	}
	network := hksDefaultNetworkInterface
	if !server.ManagementNetInterface.IsNull() {
		network = server.ManagementNetInterface.ValueString()
	}

	values := map[string]any{"createUser": nil}
	if !config.CreateUser.IsNull() {
		values["createUser"] = config.CreateUser.ValueBool()
	}

	request := sdk.AddClusterWorkerRequestServer{
		Config:     sdk.AddClusterWorkerRequestServerConfig{MapmapOfStringAny: &values},
		ServerType: &sdk.AddClusterWorkerRequestServerServerType{Id: &serverType},
		Name:       name,
		Plan:       sdk.AddClusterWorkerRequestServerPlan{Id: server.ServicePlanId.ValueInt64Pointer()},
		Network:    &sdk.AddClusterWorkerRequestServerNetwork{Name: network},
		NodeCount:  &nodeCount,
		SshPort:    &port,
		DataDevice: &dataDevice,
		Hostname:   *sdk.NewNullableString(&name),
		// One existing host goes in the singular sshHost field. The disk
		// options are what the cluster was created with; the API reads
		// lvmEnabled as the string "on".
		SshHost:      sdk.PtrString(host),
		LvmEnabled:   sdk.PtrString(onOff(server.LvmEnabled.ValueBool())),
		SoftwareRaid: sdk.PtrBool(server.SoftwareRaidEnabled.ValueBool()),
	}
	// The cloud is the cluster's; the API defaults to it when none is sent.
	// The key pair goes as sshKeyPair: the API turns it into config.provisionKey
	// itself, and also uses it for the connectivity check.
	if !server.SshKeyPairId.IsNull() {
		request.SshKeyPair = &sdk.AddClusterWorkerRequestServerSshKeyPair{Id: server.SshKeyPairId.ValueInt64Pointer()}
	}
	if !server.SshUsername.IsNull() {
		request.SshUsername = server.SshUsername.ValueStringPointer()
	}
	if server.SshKeyPairId.IsNull() && !password.IsNull() && !password.IsUnknown() {
		request.SshPassword = *sdk.NewNullableString(password.ValueStringPointer())
	}
	if !server.Visibility.IsNull() {
		request.Visibility = server.Visibility.ValueStringPointer()
	}
	if !server.NetworkDomain.IsNull() {
		request.NetworkDomain = *sdk.NewNullableString(server.NetworkDomain.ValueStringPointer())
	}

	return sdk.AddClusterWorkerRequest{Server: &request}
}

func removeHKSWorker(
	ctx context.Context,
	client *sdk.APIClient,
	clusterID int64,
	address netip.Addr,
) diag.Diagnostics {
	var diags diag.Diagnostics

	workers, err := listHKSWorkers(ctx, client, clusterID)
	if err != nil {
		diags.AddError(hksWorkerOperation, err.Error())

		return diags
	}

	worker := findHKSWorker(workers, address)
	if worker == nil {
		// Already gone, for example after a retried apply.
		return diags
	}
	if worker.Id == nil {
		diags.AddError(hksWorkerOperation, fmt.Sprintf("cluster %d: worker %s has no server ID", clusterID, address))

		return diags
	}

	for attempt := 1; ; attempt++ {
		tflog.Info(ctx, "removing HKS worker", map[string]any{
			"cluster": clusterID, "host": address.String(), "server": *worker.Id, "attempt": attempt,
		})

		// The cluster endpoint cordons and drains the node before removing it.
		// The generic server delete is not used: it would remove infrastructure.
		result, hresp, err := client.ClustersAPI.DeleteClusterWorker(ctx, clusterID, *worker.Id).Execute()
		if err := errfmt.CheckDeleted(result, err, hresp); err != nil {
			diags.AddError(hksWorkerOperation, fmt.Sprintf("cluster %d: remove worker %s (server %d): %s",
				clusterID, address, *worker.Id, err))

			return diags
		}

		err = waitForHKSWorker(ctx, client, clusterID, address, false, hksWorkerRemoveRetryAfter)
		switch {
		case err == nil:
			return diags
		case !errors.Is(err, errHKSWorkerStillPresent):
			diags.AddError(hksWorkerOperation, fmt.Sprintf("cluster %d: remove worker %s: %s", clusterID, address, err))

			return diags
		case attempt >= hksWorkerRemoveAttempts:
			// Morpheus accepted every removal, drained the node, and did not
			// remove it (see hksWorkerRemoveRetryAfter).
			diags.AddError(hksWorkerOperation, fmt.Sprintf("cluster %d: remove worker %s (server %d): "+
				"Morpheus accepted the removal %d times, but the worker is still in the cluster after %s. "+
				"The appliance drains the node and then deletes it from Kubernetes under the name it has recorded "+
				"for the server; the cluster's history in Morpheus shows the step that did not complete.",
				clusterID, address, *worker.Id, attempt, time.Duration(attempt)*hksWorkerRemoveRetryAfter))

			return diags
		}

		tflog.Warn(ctx, "HKS worker still in the cluster after its removal; issuing the removal again", map[string]any{
			"cluster": clusterID, "host": address.String(), "server": *worker.Id, "waited": hksWorkerRemoveRetryAfter.String(),
		})
	}
}

// waitForHKSWorker polls until the worker with the given address is ready
// (present) or gone (!present), for at most maxElapsed; the caller's context
// bounds the wait as well. A removed worker that is still there at the end is
// reported as errHKSWorkerStillPresent.
func waitForHKSWorker(
	ctx context.Context,
	client *sdk.APIClient,
	clusterID int64,
	address netip.Addr,
	present bool,
	maxElapsed time.Duration,
) error {
	_, err := backoff.Retry(ctx, func() (struct{}, error) {
		workers, err := listHKSWorkers(ctx, client, clusterID)
		if err != nil {
			return struct{}{}, err
		}

		worker := findHKSWorker(workers, address)
		if !present {
			if worker != nil {
				return struct{}{}, errHKSWorkerStillPresent
			}

			return struct{}{}, nil
		}

		return struct{}{}, hksWorkerReady(worker)
	}, backoff.WithBackOff(backoff.NewConstantBackOff(hksWorkerPollInterval)), backoff.WithMaxElapsedTime(maxElapsed))

	return err
}
