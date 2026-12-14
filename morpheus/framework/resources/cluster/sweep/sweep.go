// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

//go:build sweep

package sweep

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"

	testsweep "github.com/HPE/terraform-provider-hpe/morpheus/testhelpers/sweep"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/getsafe"
)

const sweeperName = "hpe_morpheus_cluster"

func init() {
	testsweep.RegisterTypedAPISweeper(
		sweeperName,
		// List cluster resources.
		func(ctx context.Context, client *sdk.APIClient) (
			[]sdk.ListClusters200ResponseAllOfClustersInner,
			*http.Response,
			error,
		) {
			resp, hresp, err := client.ClustersAPI.ListClusters(ctx).Execute()
			if resp == nil {
				return nil, hresp, err
			}

			return getsafe.Get(&resp.Clusters), hresp, err
		},
		// Is this a test cluster? Cluster names become node hostnames, so the
		// HKS tests use the prefix in lower case.
		func(item sdk.ListClusters200ResponseAllOfClustersInner) bool {
			name, ok := getsafe.GetOk(item.Name)
			if !ok || name == nil {
				return false
			}

			return strings.HasPrefix(*name, testsweep.TestResourcePrefix) ||
				strings.HasPrefix(*name, strings.ToLower(testsweep.TestResourcePrefix))
		},
		// Delete the test cluster as the resource deletes it: an HKS cluster on
		// a Manual layout runs on existing machines, which are kept (see
		// hksDeleteRequest); every other cluster is deleted with force only.
		// Other Manual layouts (HVM, Docker) are not HKS, so the layout is
		// looked up as the resource looks it up: its group and provision types.
		func(
			ctx context.Context,
			client *sdk.APIClient,
			item sdk.ListClusters200ResponseAllOfClustersInner,
		) (*http.Response, error) {
			id, ok := getsafe.GetOk(item.Id)
			if !ok || id == nil {
				return nil, fmt.Errorf("could not get ID")
			}

			request := client.ClustersAPI.DeleteCluster(ctx, *id).Force("on")
			if keepsMachines(ctx, client, item) {
				request = request.RemoveInstances("off").RemoveResources("off").PreserveVolumes("on").ReleaseFloatingIps("off")
			}
			_, hresp, err := request.Execute()

			return hresp, err
		},
		// Ignore (i.e. just log) "not found" and "forbidden" errors.
		testsweep.WithIgnoreListStatuses[sdk.ListClusters200ResponseAllOfClustersInner](
			http.StatusNotFound,
			http.StatusForbidden,
		),
		testsweep.WithDependencies[sdk.ListClusters200ResponseAllOfClustersInner](
			"hpe_morpheus_cluster_affinity_group",
			"hpe_morpheus_cluster_namespace",
		),
	)
}

// keepsMachines reports whether the cluster is an HKS cluster on a Manual
// layout, whose machines the resource keeps on deletion. The decision fails
// closed: a cluster that cannot be classified keeps its machines. Only a
// list item that names another provision type is known not to be one; a
// Manual one, or one whose list entry omits the provision type, is
// classified from its layout's own provision and group types, and a layout
// that is missing or cannot be read keeps the machines too.
func keepsMachines(ctx context.Context, client *sdk.APIClient, item sdk.ListClusters200ResponseAllOfClustersInner) bool {
	if item.Layout == nil || item.Layout.Id == nil {
		return true
	}
	if code := item.Layout.ProvisionTypeCode; code != nil && *code != "manual" {
		return false
	}

	resp, _, err := client.ClusterLayoutsAPI.GetClusterLayout(ctx, *item.Layout.Id).Execute()
	if err != nil || resp == nil || resp.Layout == nil ||
		resp.Layout.ProvisionType == nil || resp.Layout.ProvisionType.Code == nil ||
		resp.Layout.GroupType == nil || resp.Layout.GroupType.Code == nil {
		return true
	}

	return *resp.Layout.ProvisionType.Code == "manual" && *resp.Layout.GroupType.Code == "kubernetes-cluster"
}
