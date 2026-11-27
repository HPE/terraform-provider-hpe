// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/resource"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/errfmt"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/versioncheck"
)

// Unlike the optional networking gate, membership mutation fails closed when
// the layout cannot be identified. A typed config block is not proof of type.
func hvmScalingLayout(ctx context.Context, client *sdk.APIClient, layoutID int64) (bool, error) {
	response, httpResponse, err := client.ClusterLayoutsAPI.GetClusterLayout(ctx, layoutID).Execute()
	if err := errfmt.CheckResponse(err, httpResponse); err != nil {
		return false, err
	}
	if response == nil || response.Layout == nil {
		return false, fmt.Errorf("missing cluster layout")
	}

	return eligibleHVMLayout(response.Layout)
}

func eligibleHVMLayout(layout *sdk.GetClusterLayout200ResponseLayout) (bool, error) {
	if layout == nil || layout.GroupType == nil || layout.GroupType.Code == nil ||
		layout.ProvisionType == nil || layout.ProvisionType.Code == nil {
		return false, fmt.Errorf("layout does not identify cluster and provision types")
	}
	if *layout.GroupType.Code != clusterTypeCodeMVM || *layout.ProvisionType.Code != "manual" {
		return false, nil
	}
	if layout.ClusterVersion == nil {
		return false, fmt.Errorf("layout does not report clusterVersion")
	}
	version, err := versioncheck.Parse(*layout.ClusterVersion)
	if err != nil {
		return false, fmt.Errorf("invalid cluster layout version")
	}
	eligible, err := versioncheck.Satisfies(version, ClusterHvmVirtSwitchMinLayoutVersion)
	if err != nil || !eligible {
		return false, err
	}
	for _, set := range layout.ComputeServers {
		if set.ComputeServerType != nil && set.ComputeServerType.Code != nil &&
			*set.ComputeServerType.Code == "mvmHost" && set.ComputeServerType.Id != nil &&
			*set.ComputeServerType.Id > 0 && set.DynamicCount != nil && *set.DynamicCount {
			return true, nil
		}
	}

	return false, fmt.Errorf("HVM layout has no dynamic hypervisor set")
}

// Resolve the add-worker type from the same freshly validated layout response.
// A second unvalidated fetch would allow the layout/type used by an add to
// differ from the layout that passed the earlier plan/update checks.
func hvmScalingWorkerType(ctx context.Context, client *sdk.APIClient, layoutID int64) (int64, error) {
	response, httpResponse, err := client.ClusterLayoutsAPI.GetClusterLayout(ctx, layoutID).Execute()
	if err := errfmt.CheckResponse(err, httpResponse); err != nil {
		return 0, err
	}
	if response == nil || response.Layout == nil {
		return 0, fmt.Errorf("missing cluster layout")
	}
	eligible, err := eligibleHVMLayout(response.Layout)
	if err != nil {
		return 0, err
	}
	if !eligible {
		return 0, fmt.Errorf("layout is no longer eligible for HVM scaling")
	}
	for _, set := range response.Layout.ComputeServers {
		if set.DynamicCount != nil && *set.DynamicCount && set.ComputeServerType != nil &&
			set.ComputeServerType.Code != nil && *set.ComputeServerType.Code == "mvmHost" &&
			set.ComputeServerType.Id != nil && *set.ComputeServerType.Id > 0 {
			return *set.ComputeServerType.Id, nil
		}
	}

	return 0, fmt.Errorf("eligible HVM hypervisor type was not found")
}

func verifyHVMScalingTarget(ctx context.Context, client *sdk.APIClient, clusterID, layoutID int64) error {
	response, httpResponse, err := client.ClustersAPI.GetCluster(ctx, clusterID).Execute()
	if err := errfmt.CheckResponse(err, httpResponse); err != nil {
		return err
	}
	if response == nil || response.Cluster == nil || response.Cluster.Id == nil || *response.Cluster.Id != clusterID ||
		response.Cluster.Layout == nil || response.Cluster.Layout.Id == nil || *response.Cluster.Layout.Id != layoutID {
		return fmt.Errorf("cannot verify cluster identity and layout for membership changes")
	}
	typ := response.Cluster.Type.Get()
	if typ == nil || typ.Name == nil || clusterTypeCodeForName(*typ.Name) != clusterTypeCodeMVM {
		return fmt.Errorf("target is not an HVM cluster")
	}
	eligible, err := hvmScalingLayout(ctx, client, layoutID)
	if err != nil {
		return err
	}
	if !eligible {
		return fmt.Errorf("in-place membership changes require an HVM 2.0 Manual layout")
	}
	if _, err := checkHVMSDNQuiescent(ctx, client, clusterID); err != nil {
		return err
	}

	return nil
}

// validateHVMScalingPlan governs a change to the hosts of an HVM cluster
// whose membership Terraform manages (config_hvm and server.ssh_hosts
// configured). On an eligible HVM 2.0 Manual layout the hosts change in
// place, so the membership cannot be dropped from the configuration -- it
// would be read as removing every host -- and the cluster's SDN must be
// settled before a change. On any other layout a change to the hosts
// replaces the cluster, as it did before hosts were managed in place.
// Dropping config_hvm for the generic config block is a change to the
// record, not to the hosts, and is left to the blocks' own semantics: the
// hosts then stop being managed in place.
func (r *Resource) validateHVMScalingPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var prior, plan ClusterModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || !usesHVMHosts(prior) {
		return
	}
	if plan.ConfigHvm.IsNull() || plan.Server.IsNull() || plan.Server.IsUnknown() || plan.Server.SshHosts.IsUnknown() ||
		plan.LayoutId.IsUnknown() || !plan.LayoutId.Equal(prior.LayoutId) {
		// Without config_hvm the hosts are no longer managed in place, and a
		// change to them replaces the cluster by ssh_hosts' own modifier; a
		// missing server is reported as such; an unknown value cannot be
		// judged; a layout change replaces the cluster.
		return
	}
	discards := plan.Server.SshHosts.IsNull()
	if !discards && plan.Server.SshHosts.Equal(prior.Server.SshHosts) {
		return
	}
	client, err := r.NewClient(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Cannot validate HVM scaling", "A configured appliance client is required.")

		return
	}
	eligible, err := hvmScalingLayout(ctx, client, plan.LayoutId.ValueInt64())
	if err != nil {
		resp.Diagnostics.AddError("Cannot validate HVM scaling", err.Error())

		return
	}
	if !eligible {
		// A layout that predates in-place management: a change to the hosts
		// replaces the cluster, as it always did.
		resp.RequiresReplace = append(resp.RequiresReplace, hvmSSHHostsPath)

		return
	}
	if discards {
		resp.Diagnostics.AddAttributeError(hvmSSHHostsPath, "Cannot discard managed HVM membership",
			"Keep server.ssh_hosts configured: this cluster's hosts are managed in place, and an empty membership "+
				"would remove them. Remove individual hosts instead; to stop managing the cluster without deleting it, "+
				"explicitly remove it from Terraform state.")

		return
	}
	if _, err := checkHVMSDNQuiescent(ctx, client, prior.Id.ValueInt64()); err != nil {
		resp.Diagnostics.AddAttributeError(hvmSSHHostsPath, hvmSDNUnsettledSummary, err.Error())
	}
}
