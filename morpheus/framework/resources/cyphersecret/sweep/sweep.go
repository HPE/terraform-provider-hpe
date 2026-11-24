// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

//go:build sweep

// Package sweep removes the cypher secrets the acceptance tests leave behind:
// every key of the secret/ mount whose path below the mount starts with the
// test prefix.
package sweep

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"

	testsweep "github.com/HPE/terraform-provider-hpe/morpheus/testhelpers/sweep"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/cypherapi"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/getsafe"
)

const (
	sweeperName = "hpe_morpheus_cypher_secret"
	mount       = "secret/"
)

func init() {
	testsweep.RegisterTypedAPISweeper(
		sweeperName,
		func(ctx context.Context, client *sdk.APIClient) (
			[]sdk.ListCypherKeys200ResponseAllOfCyphersInner,
			*http.Response,
			error,
		) {
			resp, hresp, err := client.CypherAPI.ListCypherKeys(ctx).Max(1000).Execute()
			if resp == nil {
				return nil, hresp, err
			}

			return resp.Cyphers, hresp, err
		},
		func(item sdk.ListCypherKeys200ResponseAllOfCyphersInner) bool {
			key, ok := getsafe.GetOk(item.ItemKey)
			if !ok || key == nil || !strings.HasPrefix(*key, mount) {
				return false
			}

			return strings.HasPrefix(strings.TrimPrefix(*key, mount), testsweep.TestResourcePrefix)
		},
		func(
			ctx context.Context,
			client *sdk.APIClient,
			item sdk.ListCypherKeys200ResponseAllOfCyphersInner,
		) (*http.Response, error) {
			key, ok := getsafe.GetOk(item.ItemKey)
			if !ok || key == nil {
				return nil, fmt.Errorf("could not get the cypher key")
			}

			// The raw call: the SDK would escape the key's slashes.
			return cypherapi.Call(ctx, client, http.MethodDelete, *key, "", nil, nil)
		},
	)
}
