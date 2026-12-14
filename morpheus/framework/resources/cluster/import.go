// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster

import (
	"context"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
)

var _ resource.ResourceWithImportState = &Resource{}

func (r *Resource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id, ok := wo.Import(ctx, req, resp)
	if !ok {
		return
	}

	clusterID, err := strconv.ParseInt(id, 10, 64)
	if err != nil || clusterID <= 0 {
		resp.Diagnostics.AddError("Invalid cluster import ID", "Expected a positive numeric cluster ID.")

		return
	}

	client, err := r.NewClient(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Creating client failed", err.Error())

		return
	}

	result, _, err := client.ClustersAPI.GetCluster(ctx, clusterID).Execute()
	if err != nil {
		resp.Diagnostics.AddError("Reading cluster failed", err.Error())

		return
	}

	var clusterType *sdk.GetCluster200ResponseClusterType
	if result != nil && result.Cluster != nil {
		clusterType = result.Cluster.Type.Get()
	}

	if clusterType == nil || clusterType.Name == nil {
		resp.Diagnostics.AddError("Unsupported cluster import", "The appliance did not identify the cluster type.")

		return
	}
	switch clusterTypeCodeForName(*clusterType.Name) {
	case clusterTypeCodeExternalKubernetes:
	case clusterTypeCodeMVM:
		if result.Cluster.Layout == nil || result.Cluster.Layout.Id == nil {
			resp.Diagnostics.AddError("Unsupported cluster import", "The HVM cluster has no identifiable layout.")

			return
		}
		eligible, err := hvmScalingLayout(ctx, client, *result.Cluster.Layout.Id)
		if err != nil || !eligible {
			resp.Diagnostics.AddError("Unsupported cluster import", "HVM import requires a verified HVM 2.0 Manual layout.")

			return
		}
	default:
		resp.Diagnostics.AddError("Unsupported cluster import",
			"Only HVM 2.0 clusters and external Kubernetes registrations support import.")

		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), types.Int64Value(clusterID))...)
}
