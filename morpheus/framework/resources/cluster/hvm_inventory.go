// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster

import (
	"context"
	"fmt"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/errfmt"
)

// inventoryClusterID is the cluster a listed host belongs to. The API
// renders serverGroup only for a cluster member, so a row without one, or
// without a positive id, cannot be attributed to any cluster.
func inventoryClusterID(row sdk.ListHosts200ResponseAllOfServersInner) (int64, error) {
	if row.ServerGroup == nil || row.ServerGroup.Id == nil || *row.ServerGroup.Id <= 0 {
		return 0, fmt.Errorf("missing server cluster identity")
	}

	return *row.ServerGroup.Id, nil
}

// completeHVMInventory deliberately requires pagination metadata. A partial
// inventory must never authorize a host removal or be recorded as drift.
// Advance by the returned count, not the requested page size: appliances may
// cap pages. Reject duplicates and changing totals rather than trust a moving
// or ignored-offset inventory; the next refresh can retry safely.
func completeHVMInventory(
	ctx context.Context,
	fetch func(int64) (*sdk.ListHosts200Response, error),
) ([]sdk.ListHosts200ResponseAllOfServersInner, error) {
	var rows []sdk.ListHosts200ResponseAllOfServersInner
	seen := map[int64]bool{}
	var offset int64
	total := int64(-1)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err := fetch(offset)
		if err != nil {
			return nil, err
		}
		if page == nil || page.Servers == nil || page.Meta == nil || page.Meta.Total == nil || *page.Meta.Total < 0 {
			return nil, fmt.Errorf("cannot verify complete host inventory: missing servers or pagination total")
		}
		if total == -1 {
			total = *page.Meta.Total
		}
		if *page.Meta.Total != total || (page.Meta.Offset != nil && *page.Meta.Offset != offset) {
			return nil, fmt.Errorf("host inventory changed or ignored pagination; retry the operation")
		}
		count := int64(len(page.Servers))
		if offset+count > total || (count == 0 && offset < total) {
			return nil, fmt.Errorf("incomplete host inventory at offset %d of %d", offset, total)
		}
		for _, row := range page.Servers {
			if row.Id == nil || *row.Id <= 0 || seen[*row.Id] {
				return nil, fmt.Errorf("host inventory contains missing or duplicate server IDs")
			}
			seen[*row.Id] = true
			rows = append(rows, row)
		}
		offset += count
		if offset == total {
			return rows, nil
		}
	}
}

func fetchHVMInventory(ctx context.Context, client *sdk.APIClient, clusterID, parentID int64) (
	[]sdk.ListHosts200ResponseAllOfServersInner, error,
) {
	return completeHVMInventory(ctx, func(offset int64) (*sdk.ListHosts200Response, error) {
		request := client.HostsAPI.ListHosts(ctx).Max(hvmHostListMax).Offset(offset).IncludeTenants(true)
		if clusterID > 0 {
			request = request.ClusterId(clusterID)
		}
		if parentID > 0 {
			request = request.ParentServerId(parentID)
		}
		response, httpResponse, err := request.Execute()
		if err := errfmt.CheckResponse(err, httpResponse); err != nil {
			return nil, err
		}

		return response, nil
	})
}

// Host inventories are permission-filtered, including in the master tenant.
// Destructive membership management initially supports only the built-in
// System Admin acting alone, with full effective inventory permissions. Other
// roles can carry explicit group/cloud denies, making an empty child listing
// unsafe. Do not use tenancy's fail-open cached guard here.
func requireHVMRemovalVisibility(ctx context.Context, client *sdk.APIClient) error {
	response, httpResponse, err := client.AuthenticationAPI.Whoami(ctx).Execute()
	if err := errfmt.CheckResponse(err, httpResponse); err != nil {
		return fmt.Errorf("cannot establish host-removal inventory visibility")
	}
	if response == nil || response.IsMasterAccount == nil || !*response.IsMasterAccount || response.User == nil ||
		len(response.User.Roles) != 1 || response.User.Roles[0].Authority == nil || *response.User.Roles[0].Authority != "System Admin" {
		return fmt.Errorf("host removal requires a master-tenant user with only the built-in System Admin role; scoped inventories cannot prove a host is empty")
	}
	required := map[string]bool{"admin-accounts": false, "admin-servers": false, "ComputeSite": false, "ComputeZone": false}
	for _, permission := range response.Permissions {
		if permission.Code != nil && permission.Access != nil && *permission.Access == "full" {
			if _, exists := required[*permission.Code]; exists {
				required[*permission.Code] = true
			}
		}
	}
	for _, granted := range required {
		if !granted {
			return fmt.Errorf("full effective inventory permissions could not be verified; host removal refused")
		}
	}

	return nil
}
