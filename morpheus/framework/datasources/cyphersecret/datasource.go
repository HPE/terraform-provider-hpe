// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

// Package cyphersecret reads a secret from the Morpheus Cypher `secret/`
// mount by its key, on the plugin framework (MORPH-21043); same schema as the
// SDKv2 data source it replaces.
package cyphersecret

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/configure"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/cypherapi"
)

const mount = "secret/"

var _ datasource.DataSource = &DataSource{}

func NewDataSource() datasource.DataSource {
	return &DataSource{}
}

type DataSource struct {
	configure.DataSourceWithMorpheusConfigure
}

func (d *DataSource) Metadata(
	_ context.Context,
	req datasource.MetadataRequest,
	resp *datasource.MetadataResponse,
) {
	resp.TypeName = req.ProviderTypeName + "_cypher_secret"
}

func (d *DataSource) Schema(
	ctx context.Context,
	_ datasource.SchemaRequest,
	resp *datasource.SchemaResponse,
) {
	resp.Schema = CypherSecretDataSourceSchema(ctx)
}

func (d *DataSource) Read(
	ctx context.Context,
	req datasource.ReadRequest,
	resp *datasource.ReadResponse,
) {
	var data CypherSecretModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	client, err := d.NewClient(ctx)
	if err != nil {
		resp.Diagnostics.AddError("creating client failed", err.Error())

		return
	}

	key := strings.TrimPrefix(data.Key.ValueString(), mount)
	path := mount + key

	// Read through the resource package's raw call: the generated SDK would
	// escape the path's slashes, which the appliance rejects.
	var read sdk.GetCypherKey200Response

	hresp, err := cypherapi.Call(ctx, client, http.MethodGet, path, "", nil, &read)
	if hresp != nil && hresp.StatusCode == http.StatusNotFound {
		resp.Diagnostics.AddError("read cypher secret data source", fmt.Sprintf("no cypher secret at %s", path))

		return
	}

	if err != nil {
		resp.Diagnostics.AddError("read cypher secret data source", fmt.Sprintf("secret %s: %s", path, err.Error()))

		return
	}

	if read.Cypher == nil {
		resp.Diagnostics.AddError("read cypher secret data source", fmt.Sprintf("secret %s: the response carried no cypher record", path))

		return
	}

	if read.Cypher.Id != nil {
		data.Id = types.Int64Value(int64(*read.Cypher.Id))
	}

	switch {
	case read.LeaseDuration != nil:
		data.Ttl = types.Int64Value(int64(*read.LeaseDuration))
	case read.Cypher.LeaseTimeout != nil:
		data.Ttl = types.Int64Value(*read.Cypher.LeaseTimeout)
	default:
		data.Ttl = types.Int64Value(0)
	}

	// A string secret is value; an object-mode secret is value_json, the
	// stored object encoded with its keys sorted.
	data.Value, data.ValueJson = types.StringNull(), types.StringNull()

	switch {
	case read.Data != nil && read.Data.MapmapOfStringAny != nil && *read.Data.MapmapOfStringAny != nil:
		b, err := json.Marshal(*read.Data.MapmapOfStringAny)
		if err != nil {
			resp.Diagnostics.AddError("read cypher secret data source", fmt.Sprintf("secret %s: encoding the object: %s", path, err))

			return
		}

		data.ValueJson = types.StringValue(string(b))
	case read.Data != nil && read.Data.String != nil:
		data.Value = types.StringValue(*read.Data.String)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}
