// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/cenkalti/backoff/v5"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"

	"github.com/HPE/terraform-provider-hpe/morpheus/utils/errfmt"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/sdkfuncs"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/wodigest"
	"github.com/HPE/terraform-provider-hpe/utils/cleanup"
	"github.com/HPE/terraform-provider-hpe/utils/convert"
)

const (
	createOperation = "create cluster resource"
)

var (
	CreateTargetStatuses = []string{clusterStatusOk}

	CreateErrorStatuses = []string{
		clusterStatusCancelled,
		clusterStatusDenied,
		clusterStatusFailed,
		clusterStatusDeprovisioned,
		clusterStatusDeprovisioning,
		clusterStatusPendingRemoval,
		clusterStatusStopping,
		clusterStatusRemoved,
		clusterStatusRemoving,
		clusterStatusWarning,
	}
)

func (r *Resource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config ClusterModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Get timeout from HCL if set, the default is 45 minutes (90 for HKS)
	defaultTimeout := 45 * time.Minute
	if usesHKS(plan) {
		defaultTimeout = hksDefaultTimeout
	}
	createTimeout, diags := plan.Timeouts.Create(ctx, defaultTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	ctx, cancel := context.WithTimeout(ctx, createTimeout)
	defer cancel()

	addClusterReq := &sdk.AddClusterRequest{}
	addClusterReq.Cluster = &sdk.AddClusterRequestCluster{}

	if !plan.CloudId.IsNull() && !plan.CloudId.IsUnknown() {
		addClusterReq.Cluster.Cloud.Id = plan.CloudId.ValueInt64Pointer()
	}

	if !plan.Name.IsNull() && !plan.Name.IsUnknown() {
		addClusterReq.Cluster.Name = plan.Name.ValueString()
	}

	// Cluster type code
	// Read from TF config if using generic config,
	// otherwise set it based off the static config used.
	switch {
	case !plan.Config.IsNull():
		if !plan.ClusterTypeCode.IsNull() && !plan.ClusterTypeCode.IsUnknown() {
			v := plan.ClusterTypeCode.ValueString()
			addClusterReq.Cluster.Type = sdk.AddClusterRequestClusterType{String: &v}
		}
	case !plan.ConfigHvm.IsNull() && !plan.ConfigHvm.IsUnknown():
		v := clusterTypeCodeMVM
		addClusterReq.Cluster.Type = sdk.AddClusterRequestClusterType{String: &v}
	case !plan.ConfigExternalKubernetes.IsNull() && !plan.ConfigExternalKubernetes.IsUnknown():
		v := clusterTypeCodeExternalKubernetes
		addClusterReq.Cluster.Type = sdk.AddClusterRequestClusterType{String: &v}
	}

	if !plan.Description.IsNull() && !plan.Description.IsUnknown() {
		addClusterReq.Cluster.Description = plan.Description.ValueStringPointer()
	}

	if !plan.GroupId.IsNull() && !plan.GroupId.IsUnknown() {
		addClusterReq.Cluster.Group = &sdk.AddClusterRequestClusterGroup{
			Id: plan.GroupId.ValueInt64Pointer(),
		}
	}

	if !plan.LayoutId.IsNull() && !plan.LayoutId.IsUnknown() {
		addClusterReq.Cluster.Layout.Id = plan.LayoutId.ValueInt64Pointer()
	}

	if !plan.WorkflowId.IsNull() && !plan.WorkflowId.IsUnknown() {
		addClusterReq.Cluster.TaskSetId = plan.WorkflowId.ValueInt64Pointer()
	}

	// server
	if !plan.Server.IsNull() && !plan.Server.IsUnknown() {
		diags := buildCreateClusterServer(ctx, plan, config, addClusterReq)
		if diags.HasError() {
			resp.Diagnostics.Append(diags...)

			return
		}
	}

	// labels
	if !plan.Labels.IsNull() && !plan.Labels.IsUnknown() {
		labels, err := convert.SetToStrSlice(plan.Labels)
		if err != nil {
			resp.Diagnostics.AddError(
				createOperation,
				"cluster "+plan.Name.ValueString()+": failed to parse label: "+err.Error(),
			)

			return
		}

		addClusterReq.Cluster.Labels = labels
	}

	client, err := r.NewClient(ctx)
	if err != nil {
		resp.Diagnostics.AddError("creating client failed", err.Error())

		return
	}

	// Gate HVM 2.0 network fields on the selected layout's clusterVersion.
	if !plan.ConfigHvm.IsNull() && !plan.ConfigHvm.IsUnknown() &&
		!plan.LayoutId.IsNull() && !plan.LayoutId.IsUnknown() {
		resp.Diagnostics.Append(requireHvm2Layout(
			ctx, client, plan.LayoutId.ValueInt64(), plan.ConfigHvm,
		)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	// An external Kubernetes registration only makes sense with a layout of
	// provision type "external"; refuse anything else before the API call.
	if !plan.ConfigExternalKubernetes.IsNull() && !plan.ConfigExternalKubernetes.IsUnknown() &&
		!plan.LayoutId.IsNull() && !plan.LayoutId.IsUnknown() {
		resp.Diagnostics.Append(requireExternalLayout(
			ctx, client, plan.LayoutId.ValueInt64(),
		)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	// HKS: validate against the layout and add the Kubernetes settings.
	if usesHKS(plan) {
		resp.Diagnostics.Append(buildHKSCreateRequest(ctx, client, plan, addClusterReq.Cluster)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	clusterResp, httpResp, err := client.ClustersAPI.AddCluster(ctx).
		AddClusterRequest(*addClusterReq).Execute()
	if err != nil || httpResp.StatusCode != http.StatusOK {
		resp.Diagnostics.AddError(createOperation, errfmt.ErrMsg(err, httpResp))

		return
	}

	if clusterResp.Success != nil && !*clusterResp.Success {
		resp.Diagnostics.AddError(createOperation, errfmt.RefusalMessage(clusterResp.AdditionalProperties))

		return
	}

	if clusterResp.Cluster == nil {
		resp.Diagnostics.AddError("API returned nil", "Cluster is nil in the response")

		return
	}

	if clusterResp.Cluster.Id == nil {
		resp.Diagnostics.AddError("API returned nil", "Cluster ID is nil in the response")

		return
	}

	clusterId := *clusterResp.Cluster.Id
	plan.Id = convert.Int64ToType(&clusterId)

	// Record the configured-value digests unconditionally, right after the
	// create call succeeded and before any early return, so that even a failed
	// read-back leaves the configured-value digests on record (the appliance
	// baseline is only taken later, after a successful read-back).
	resp.Diagnostics.Append(wo.Store(ctx, resp.Private, req.Config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// write the ID now
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	taintResourceState := func(id int64) {
		cleanup.TaintResourceState(ctx, cleanup.TaintResourceStateConfig{
			ResourceType: "cluster",
			ResourceID:   id,
			StateWriter:  &resp.State,
			Diagnostics:  &resp.Diagnostics,
		})
	}

	// Polling
	waitForReady := func() (string, error) {
		resp, hresp, err := client.ClustersAPI.GetCluster(ctx, clusterId).Execute()
		if err != nil {
			if hresp == nil || hresp.StatusCode != http.StatusOK {
				return "", backoff.Permanent(err)
			}
		}

		// Get cluster
		cluster := resp.Cluster
		if cluster == nil {
			return "", backoff.Permanent(fmt.Errorf("cluster %d: GET returned empty cluster", clusterId))
		}

		// Get status
		status := cluster.Status
		if status == nil {
			return "", backoff.Permanent(fmt.Errorf("cluster %d: GET returned empty status", clusterId))
		}

		if usesHKS(plan) {
			return *status, checkHKSCreateReady(ctx, client, clusterId, plan, cluster)
		}

		return *status, checkStatusDone(
			*status,
			CreateTargetStatuses,
			CreateErrorStatuses,
		)
	}

	if status, err := backoff.Retry(
		ctx,
		waitForReady,
		backoff.WithBackOff(backoff.NewConstantBackOff(5*time.Second)),
		backoff.WithMaxElapsedTime(createTimeout),
	); err != nil {
		if usesHKS(plan) {
			// checkHKSCreateReady's errors say which node is not ready.
			resp.Diagnostics.AddError(
				createOperation,
				fmt.Sprintf("cluster %d: provisioning failed (status %q): %s", clusterId, status, err),
			)
		} else if status == "" {
			errUnwrapped := errors.Unwrap(err)
			if errUnwrapped != nil {
				resp.Diagnostics.AddError(
					"create cluster resource",
					fmt.Sprintf(
						"cluster %d: provisioning failed: %v",
						clusterId,
						errUnwrapped,
					),
				)
			} else {
				resp.Diagnostics.AddError(
					"create cluster resource",
					fmt.Sprintf(
						"cluster %d: provisioning failed - unknown error",
						clusterId,
					),
				)
			}
		} else {
			resp.Diagnostics.AddError(
				"create cluster resource",
				fmt.Sprintf(
					"cluster %d: provisioning failed current status is: %s",
					clusterId,
					status,
				),
			)
		}
		taintResourceState(clusterId)

		return
	}

	plan.WriteOnlyRevision = wodigest.NewRevision()

	// Attach the host profile, if one was requested. This uses the dedicated
	// cluster host-profile endpoint rather than the cluster create body.
	if !plan.HostProfileId.IsNull() && !plan.HostProfileId.IsUnknown() {
		if resp.Diagnostics.Append(applyClusterHostProfile(
			ctx, clusterId, client, plan.HostProfileId,
		)...); resp.Diagnostics.HasError() {
			// The cluster itself provisioned successfully; only the host-profile
			// attach failed. The cluster ID was already persisted to state at the
			// "write the ID now" step above, so the cluster is tracked (and, since
			// Create returns an error, tainted) rather than leaked. Try to replace
			// that minimal state with a fresh read so it reflects the cluster that
			// exists on the appliance -- including whatever profile did or did not
			// attach -- rather than tainting and destroying a healthy cluster. The
			// attach failure is still surfaced through the diagnostics.
			if rb, _, found, rdiag := getClusterAsState(
				ctx, clusterId, client, plan, false,
			); found && !rdiag.HasError() {
				resp.Diagnostics.Append(resp.State.Set(ctx, &rb)...)
			} else {
				// Read-back failed: surface its diagnostics instead of
				// dropping them. State keeps the ID written above.
				resp.Diagnostics.Append(rdiag...)
			}

			return
		}
	}

	state, read, found, diag := getClusterAsState(ctx, clusterId, client, plan, false)
	if resp.Diagnostics.Append(diag...); resp.Diagnostics.HasError() {
		return
	}
	if !found {
		resp.Diagnostics.AddError(readOperation, fmt.Sprintf("cluster %d not found after create", clusterId))

		return
	}

	// host_profile_id is a plain Optional attribute, so Terraform requires the
	// value in the post-apply state to equal the planned value. getClusterAsState
	// fills it from an unconditional live read, which is what we want on Read (so
	// out-of-band attach/detach surfaces as drift) but which could diverge from
	// the plan here -- e.g. a profile attached out of band between the attach
	// above and this read-back -- and trip "provider produced inconsistent result
	// after apply". We just reconciled the appliance to the plan, so pin the
	// planned value in state and let the next Read detect any later drift.
	state.HostProfileId = plan.HostProfileId

	// Record the appliance-hash drift baseline only now that the read-back
	// succeeded, so private state and state move together. clusterHostHashes
	// reads each host so the per-host sshPasswordHash map for the password we
	// just set becomes the baseline compared on every later read. An external
	// Kubernetes registration has no hosts; its baseline is the digest of the
	// credentials the GET echoed back.
	resp.Diagnostics.Append(wo.Observe(ctx, resp.Private,
		driftDigest(ctx, client, clusterId, state, read))...)

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
}

func buildCreateClusterServer(
	ctx context.Context,
	plan ClusterModel,
	config ClusterModel,
	req *sdk.AddClusterRequest,
) diag.Diagnostics {
	diags := diag.Diagnostics{}
	name := plan.Name.ValueString()
	server := &sdk.AddClusterRequestClusterServer{}

	// the basic types
	if !plan.Server.Hostname.IsNull() && !plan.Server.Hostname.IsUnknown() {
		server.Hostname = *sdk.NewNullableString(plan.Server.Hostname.ValueStringPointer())
	}

	if !plan.Server.Name.IsNull() && !plan.Server.Name.IsUnknown() {
		server.Name = plan.Server.Name.ValueString()
	}

	if !plan.Server.NetworkDomain.IsNull() && !plan.Server.NetworkDomain.IsUnknown() {
		server.NetworkDomain = *sdk.NewNullableString(plan.Server.NetworkDomain.ValueStringPointer())
	}

	if !plan.Server.ServicePlanId.IsNull() && !plan.Server.ServicePlanId.IsUnknown() {
		server.Plan = sdk.AddClusterRequestClusterServerPlan{
			Id: plan.Server.ServicePlanId.ValueInt64Pointer(),
		}
	}

	if !plan.Server.SshPort.IsNull() && !plan.Server.SshPort.IsUnknown() {
		server.SshPort = plan.Server.SshPort.ValueInt64Pointer()
	}

	// need config for getting the value of ssh password - it's write-only so isn't in plan
	if !config.Server.SshPasswordWo.IsNull() && !config.Server.SshPasswordWo.IsUnknown() {
		server.SshPassword = *sdk.NewNullableString(config.Server.SshPasswordWo.ValueStringPointer())
	}

	if !plan.Server.SshUsername.IsNull() && !plan.Server.SshUsername.IsUnknown() {
		server.SshUsername = plan.Server.SshUsername.ValueStringPointer()
	}

	if !plan.Server.SshKeyPairId.IsNull() && !plan.Server.SshKeyPairId.IsUnknown() {
		server.SshKeyPair = &sdk.AddClusterRequestClusterServerSshKeyPair{
			Id: plan.Server.SshKeyPairId.ValueInt64Pointer(),
		}
	}

	if !plan.Server.UserGroupId.IsNull() && !plan.Server.UserGroupId.IsUnknown() {
		server.UserGroup = &sdk.AddClusterRequestClusterServerUserGroup{
			Id: plan.Server.UserGroupId.ValueInt64Pointer(),
		}
	}

	if !plan.Server.Visibility.IsNull() && !plan.Server.Visibility.IsUnknown() {
		server.Visibility = plan.Server.Visibility.ValueStringPointer()
	}

	if !plan.Server.DataDevice.IsNull() && !plan.Server.DataDevice.IsUnknown() {
		server.DataDevice = plan.Server.DataDevice.ValueStringPointer()
	}

	if !plan.Server.LvmEnabled.IsNull() && !plan.Server.LvmEnabled.IsUnknown() {
		// The API reads lvmEnabled as the string "on"; a boolean is not read.
		server.LvmEnabled = sdk.PtrString(onOff(plan.Server.LvmEnabled.ValueBool()))
	}

	if !plan.Server.ManagementNetInterface.IsNull() && !plan.Server.ManagementNetInterface.IsUnknown() {
		server.Network = &sdk.AddClusterRequestClusterServerNetwork{
			Name: plan.Server.ManagementNetInterface.ValueString(),
		}
	}

	// the sets

	// network interfaces
	if !plan.Server.NetworkInterfaces.IsNull() && !plan.Server.NetworkInterfaces.IsUnknown() {
		nis, diags := convert.FromSetType(ctx, plan.Server.NetworkInterfaces, createNetworkInterfacesMapper)
		if diags.HasError() {
			return diags
		}

		server.NetworkInterfaces = nis

	}

	// security groups
	if !plan.Server.SecurityGroups.IsNull() && !plan.Server.SecurityGroups.IsUnknown() {
		securityGroups, err := convert.SetToStrSlice(plan.Server.SecurityGroups)
		if err != nil {
			diags.AddError("failed to convert security_groups to slice of strings", err.Error())

			return diags
		}

		server.SecurityGroups = securityGroups
	}

	// ssh hosts
	if !plan.Server.SshHosts.IsNull() && !plan.Server.SshHosts.IsUnknown() {
		hosts, diags := convert.FromSetType(ctx, plan.Server.SshHosts, createSSHHostsMapper)
		if diags.HasError() {
			return diags
		}

		server.SshHosts = hosts
	}

	// tags
	if !plan.Server.Tags.IsNull() && !plan.Server.Tags.IsUnknown() {
		var tags []TagsValue
		diags := plan.Server.Tags.ElementsAs(ctx, &tags, false)
		if diags.HasError() {
			return diags
		}

		var addTags []sdk.AddClusterRequestClusterServerTagsInner

		for _, v := range tags {
			addTags = append(addTags, sdk.AddClusterRequestClusterServerTagsInner{
				Name:  v.Name.ValueStringPointer(),
				Value: v.Value.ValueStringPointer(),
			})
		}

		server.Tags = addTags

	}

	// volumes
	if !plan.Server.Volumes.IsNull() && !plan.Server.Volumes.IsUnknown() {
		volumes, diags := convert.FromSetType(ctx, plan.Server.Volumes, createVolumeMapper)
		if diags.HasError() {
			return diags
		}

		server.Volumes = volumes
	}

	// set the server.config based off which config block is used...
	switch {
	// Generic config
	case !plan.Config.IsNull() && !plan.Config.IsUnknown():
		configValue := plan.Config.UnderlyingValue()
		configValueAny, err := convert.ValueToAny(ctx, configValue)
		if err != nil {
			diags.AddError(
				createOperation,
				"cluster "+name+": failed to convert config: "+err.Error(),
			)

			return diags
		}

		configDataMap, ok := configValueAny.(map[string]any)
		if !ok {
			diags.AddError(
				createOperation,
				"cluster "+name+": could not parse config value",
			)

			return diags
		}

		server.Config.MapmapOfStringAny = &configDataMap
	// HVM
	case !plan.ConfigHvm.IsNull() && !plan.ConfigHvm.IsUnknown():
		cfg := sdkfuncs.NewHvmClusterServerConfig()

		if !plan.ConfigHvm.CpuArch.IsNull() && !plan.ConfigHvm.CpuArch.IsUnknown() {
			cfg.CpuArch = plan.ConfigHvm.CpuArch.ValueStringPointer()
		}

		if !plan.ConfigHvm.CpuModel.IsNull() && !plan.ConfigHvm.CpuModel.IsUnknown() {
			cfg.CpuModel = plan.ConfigHvm.CpuModel.ValueStringPointer()
		}

		if !plan.ConfigHvm.DynamicPlacement.IsNull() && !plan.ConfigHvm.DynamicPlacement.IsUnknown() {
			cfg.DynamicPlacementMode = convert.BoolTypeToStringPointerOnOff(plan.ConfigHvm.DynamicPlacement)
		}

		if !plan.ConfigHvm.PowerPolicy.IsNull() && !plan.ConfigHvm.PowerPolicy.IsUnknown() {
			cfg.PowerPolicy = plan.ConfigHvm.PowerPolicy.ValueStringPointer()
		}

		if !plan.ConfigHvm.StorageInterfaceName.IsNull() && !plan.ConfigHvm.StorageInterfaceName.IsUnknown() {
			cfg.StorageInterfaceName = plan.ConfigHvm.StorageInterfaceName.ValueStringPointer()
		}

		if !plan.ConfigHvm.ComputeInterfaceName.IsNull() && !plan.ConfigHvm.ComputeInterfaceName.IsUnknown() {
			cfg.ComputeInterfaceName = plan.ConfigHvm.ComputeInterfaceName.ValueStringPointer()
		}

		if !plan.ConfigHvm.ComputeVlans.IsNull() && !plan.ConfigHvm.ComputeVlans.IsUnknown() {
			cfg.ComputeVlans = plan.ConfigHvm.ComputeVlans.ValueStringPointer()
		}

		if !plan.ConfigHvm.OverlayInterfaceName.IsNull() && !plan.ConfigHvm.OverlayInterfaceName.IsUnknown() {
			cfg.OverlayInterfaceName = plan.ConfigHvm.OverlayInterfaceName.ValueStringPointer()
		}

		if !plan.ConfigHvm.CreateUser.IsNull() && !plan.ConfigHvm.CreateUser.IsUnknown() {
			cfg.CreateUser = plan.ConfigHvm.CreateUser.ValueBoolPointer()
		}

		// HVM 2.0 network configuration. Only honoured by Morpheus when the
		// selected cluster layout has clusterVersion >= 2.0 (see gate.go).
		if !plan.ConfigHvm.VirtSwitchName.IsNull() && !plan.ConfigHvm.VirtSwitchName.IsUnknown() {
			cfg.VirtSwitchName = plan.ConfigHvm.VirtSwitchName.ValueStringPointer()
		}

		if !plan.ConfigHvm.Dns1.IsNull() && !plan.ConfigHvm.Dns1.IsUnknown() {
			cfg.Dns1 = plan.ConfigHvm.Dns1.ValueStringPointer()
		}

		if !plan.ConfigHvm.Dns2.IsNull() && !plan.ConfigHvm.Dns2.IsUnknown() {
			cfg.Dns2 = plan.ConfigHvm.Dns2.ValueStringPointer()
		}

		if !plan.ConfigHvm.Dns3.IsNull() && !plan.ConfigHvm.Dns3.IsUnknown() {
			cfg.Dns3 = plan.ConfigHvm.Dns3.ValueStringPointer()
		}

		if !plan.ConfigHvm.SearchDomain.IsNull() && !plan.ConfigHvm.SearchDomain.IsUnknown() {
			cfg.SearchDomain = plan.ConfigHvm.SearchDomain.ValueStringPointer()
		}

		if !plan.ConfigHvm.Ntp1.IsNull() && !plan.ConfigHvm.Ntp1.IsUnknown() {
			cfg.Ntp1 = plan.ConfigHvm.Ntp1.ValueStringPointer()
		}

		if !plan.ConfigHvm.Ntp2.IsNull() && !plan.ConfigHvm.Ntp2.IsUnknown() {
			cfg.Ntp2 = plan.ConfigHvm.Ntp2.ValueStringPointer()
		}

		if !plan.ConfigHvm.Proxy.IsNull() && !plan.ConfigHvm.Proxy.IsUnknown() {
			cfg.Proxy = plan.ConfigHvm.Proxy.ValueStringPointer()
		}

		if !plan.ConfigHvm.NoProxy.IsNull() && !plan.ConfigHvm.NoProxy.IsUnknown() {
			cfg.NoProxy = plan.ConfigHvm.NoProxy.ValueStringPointer()
		}

		cfgAnyOf := sdkfuncs.NewHvmClusterServerConfigAsAnyOf(cfg)
		server.Config.AddClusterRequestClusterServerConfigAnyOf = &cfgAnyOf
	// External Kubernetes: the credentials are write-only, so they are read
	// from the config, not the plan.
	case !plan.ConfigExternalKubernetes.IsNull() && !plan.ConfigExternalKubernetes.IsUnknown():
		cfg := externalKubernetesConfig(plan.ConfigExternalKubernetes, config.ConfigExternalKubernetes)
		server.Config.MapmapOfStringAny = &cfg
	}

	if req.Cluster == nil {
		diags.AddError("build cluster server payload", "cluster is nil")

		return diags
	}

	req.Cluster.Server = *server

	return nil
}
