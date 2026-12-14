// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

// Package instances implements a data source that lists instances.
package instances

import (
	"context"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/configure"
	providererrors "github.com/HPE/terraform-provider-hpe/morpheus/utils/errfmt"
	"github.com/HPE/terraform-provider-hpe/utils/paging"
)

const summary = "read instances data source"

// Ensure the implementation satisfies the expected interfaces.
var _ datasource.DataSource = &DataSource{}

// NewDataSource is a helper function to simplify the provider implementation.
func NewDataSource() datasource.DataSource {
	return &DataSource{}
}

// DataSource is the data source implementation.
type DataSource struct {
	configure.DataSourceWithMorpheusConfigure
	datasource.DataSource
}

// Metadata returns the data source type name.
func (d *DataSource) Metadata(
	_ context.Context,
	req datasource.MetadataRequest,
	resp *datasource.MetadataResponse,
) {
	resp.TypeName = req.ProviderTypeName + "_" + "instances"
}

// Schema defines the schema for the data source.
func (d *DataSource) Schema(
	ctx context.Context,
	_ datasource.SchemaRequest,
	resp *datasource.SchemaResponse,
) {
	resp.Schema = InstancesDataSourceSchema(ctx)
}

// Read refreshes the Terraform state with the latest data.
//
// Filtering happens in two stages, and the split matters. The structured
// arguments become query parameters and decide how much is fetched; the filter
// blocks are regular expressions evaluated here, on whatever arrived. Sending a
// regular expression to the server would fail silently — matching there is a
// SQL `like`, so `^web.*$` would be searched for as a literal and match
// nothing.
//
// That makes a configuration filtering only by block expensive: it fetches
// everything the arguments admit, which by default is every instance the
// caller can see. phraseFromFilters recovers some of that where a block offers
// a literal to narrow on.
func (d *DataSource) Read(
	ctx context.Context,
	req datasource.ReadRequest,
	resp *datasource.ReadResponse,
) {
	var config InstancesModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Compile before fetching, so an unusable expression fails immediately
	// rather than after walking the whole estate.
	filters := compileFilters(ctx, config.Filter, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	apiClient, err := d.NewClient(ctx)
	if err != nil {
		resp.Diagnostics.AddError(summary, "could not create sdk client")

		return
	}

	params := buildServerSideParams(ctx, &config, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	// A configuration that filters only by block would otherwise fetch every
	// instance. Where a name block starts with a literal, ask the server for
	// names containing it and let the block narrow what comes back.
	if params.phrase == nil {
		if phrase, ok := phraseFromFilters(filters); ok {
			params.phrase = &phrase
		}
	}

	// Every page is fetched before the filter blocks are applied. A regular
	// expression evaluated over a truncated fetch would report "no such
	// instance" for one that exists, so completeness is a correctness
	// requirement here.
	instances, err := paging.Collect(
		ctx,
		func(ctx context.Context, offset, max int64) (
			[]sdk.ListInstances200ResponseAllOfInstancesInner, int64, error,
		) {
			// The element carries none of the per-container detail, so the
			// lightest response the API offers is asked for: without it the
			// server renders a container summary for every instance returned.
			apiReq := params.apply(
				apiClient.InstancesAPI.ListInstances(ctx).
					Max(max).
					Offset(offset).
					SummaryDetails(false),
			)

			rs, hresp, err := apiReq.Execute()
			if rs == nil || err != nil || hresp.StatusCode != http.StatusOK {
				return nil, 0, fmt.Errorf("LIST failed for instances: %s",
					providererrors.ErrMsg(err, hresp))
			}

			var total int64
			if rs.Meta != nil && rs.Meta.Total != nil {
				total = *rs.Meta.Total
			}

			return rs.Instances, total, nil
		},
	)
	if err != nil {
		resp.Diagnostics.AddError(summary, err.Error())

		return
	}

	selected := selectInstances(instances, filters)

	objs := make([]attr.Value, 0, len(selected))

	for _, inst := range selected {
		v, diags := instanceToValue(ctx, inst)
		resp.Diagnostics.Append(diags...)

		if resp.Diagnostics.HasError() {
			return
		}

		objs = append(objs, v)
	}

	// The generated schema declares the element type of instances as the custom
	// InstancesType, so both the element type used here and every element must
	// be that type. A bare types.Object element fails the set's element type
	// check.
	setVal, diags := types.SetValue(InstancesValue{}.Type(ctx), objs)
	resp.Diagnostics.Append(diags...)

	if resp.Diagnostics.HasError() {
		return
	}

	config.Instances = setVal

	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}
