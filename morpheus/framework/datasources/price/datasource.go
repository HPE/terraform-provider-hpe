// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package price

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/configure"
	providererrors "github.com/HPE/terraform-provider-hpe/morpheus/utils/errfmt"
	"github.com/HPE/terraform-provider-hpe/utils/convert"
	"github.com/HPE/terraform-provider-hpe/utils/paging"
)

const (
	summary = "read price data source"

	// ErrorNoPriceFound is returned when no price matches the lookup.
	ErrorNoPriceFound = "no price found"
	// ErrorMultiplePrices is returned when a name or code matches more than one price;
	// the error names the ids that matched.
	ErrorMultiplePrices = "multiple prices found; use id"
	// ErrorNoValidSearchTerms is returned when none of id, name and code is set.
	ErrorNoValidSearchTerms = "one of id, name or code must be set"
)

var _ datasource.DataSource = &DataSource{}

// NewDataSource returns the price data source.
func NewDataSource() datasource.DataSource {
	return &DataSource{}
}

// DataSource reads one price by id, name or code.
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
	resp.TypeName = req.ProviderTypeName + "_price"
}

// Schema defines the schema for the data source.
func (d *DataSource) Schema(
	ctx context.Context,
	_ datasource.SchemaRequest,
	resp *datasource.SchemaResponse,
) {
	resp.Schema = PriceDataSourceSchema(ctx)
}

func getPriceByID(
	ctx context.Context,
	id int64,
	apiClient *sdk.APIClient,
) (*sdk.GetPrices200ResponsePrice, error) {
	rs, hresp, err := apiClient.PricesAPI.GetPrices(ctx, id).Execute()
	if rs == nil || err != nil || hresp == nil || hresp.StatusCode != http.StatusOK {
		if hresp != nil && hresp.StatusCode == http.StatusNotFound {
			return nil, errors.New(ErrorNoPriceFound)
		}

		return nil, fmt.Errorf("GET failed for price %d: %s", id, providererrors.ErrMsg(err, hresp))
	}

	if rs.Price == nil {
		return nil, errors.New(ErrorNoPriceFound)
	}

	return rs.Price, nil
}

// getPriceByFilter lists every page of prices with the API's name or
// code filter, keeps the exact matches and requires exactly one. Reading every
// page means a match, or a duplicate, beyond the first page is not missed.
//
// Inactive prices are listed too, but an active match is preferred: deleting
// a price only deactivates it, so a name or code is routinely shared by one
// active price and the deactivated ones it replaced, and the lookup must
// resolve to the active one as it always has. An inactive price is returned
// only when no active one matches, so a price that has been deactivated can
// still be read by name.
func getPriceByFilter(
	ctx context.Context,
	name, code string,
	apiClient *sdk.APIClient,
) (*sdk.GetPrices200ResponsePrice, error) {
	prices, err := paging.Collect(ctx, func(
		ctx context.Context,
		offset, max int64,
	) ([]sdk.ListPrices200ResponseAllOfPricesInner, int64, error) {
		req := apiClient.PricesAPI.ListPrices(ctx).IncludeInactive(true).Max(max).Offset(offset)
		if name != "" {
			req = req.Name(name)
		} else {
			req = req.Code(code)
		}

		rs, hresp, err := req.Execute()
		if rs == nil || err != nil || hresp == nil || hresp.StatusCode != http.StatusOK {
			return nil, 0, fmt.Errorf("LIST failed for price %s: %s", lookupTerm(name, code), providererrors.ErrMsg(err, hresp))
		}

		total := int64(0)
		if rs.Meta != nil && rs.Meta.Total != nil {
			total = *rs.Meta.Total
		}

		return rs.Prices, total, nil
	})
	if err != nil {
		return nil, err
	}

	var active, inactive []int64

	for i := range prices {
		p := &prices[i]
		// A record can be served twice when rows move between pages mid-walk.
		if p.Id == nil || slices.Contains(active, *p.Id) || slices.Contains(inactive, *p.Id) {
			continue
		}

		if (name != "" && p.Name != nil && *p.Name == name) || (code != "" && p.Code != nil && *p.Code == code) {
			// Only an explicit active: false counts as inactive.
			if p.Active != nil && !*p.Active {
				inactive = append(inactive, *p.Id)
			} else {
				active = append(active, *p.Id)
			}
		}
	}

	ids := active
	if len(ids) == 0 {
		ids = inactive
	}

	switch len(ids) {
	case 0:
		return nil, errors.New(ErrorNoPriceFound)
	case 1:
		return getPriceByID(ctx, ids[0], apiClient)
	default:
		return nil, fmt.Errorf("%s: ids %s match %s", ErrorMultiplePrices, joinIDs(ids), lookupTerm(name, code))
	}
}

// lookupTerm names what a lookup searched for, for an error message.
func lookupTerm(name, code string) string {
	if name != "" {
		return fmt.Sprintf("name %q", name)
	}

	return fmt.Sprintf("code %q", code)
}

// joinIDs lists ids in ascending order.
func joinIDs(ids []int64) string {
	sorted := slices.Clone(ids)
	slices.Sort(sorted)

	parts := make([]string, 0, len(sorted))
	for _, id := range sorted {
		parts = append(parts, strconv.FormatInt(id, 10))
	}

	return strings.Join(parts, ", ")
}

func getPrice(
	ctx context.Context,
	data PriceModel,
	apiClient *sdk.APIClient,
) (*sdk.GetPrices200ResponsePrice, error) {
	switch {
	case !data.Id.IsNull() && !data.Id.IsUnknown():
		return getPriceByID(ctx, data.Id.ValueInt64(), apiClient)
	case !data.Name.IsNull() && !data.Name.IsUnknown():
		return getPriceByFilter(ctx, data.Name.ValueString(), "", apiClient)
	case !data.Code.IsNull() && !data.Code.IsUnknown():
		return getPriceByFilter(ctx, "", data.Code.ValueString(), apiClient)
	default:
		return nil, errors.New(ErrorNoValidSearchTerms)
	}
}

// Read looks the price up and maps it onto the model.
func (d *DataSource) Read(
	ctx context.Context,
	req datasource.ReadRequest,
	resp *datasource.ReadResponse,
) {
	var data PriceModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	apiClient, err := d.NewClient(ctx)
	if err != nil {
		resp.Diagnostics.AddError(summary, "could not create sdk client")

		return
	}

	p, err := getPrice(ctx, data, apiClient)
	if err != nil {
		resp.Diagnostics.AddError(summary, err.Error())

		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, priceToModel(p))...)
}

// priceToModel maps the API's price onto the data source model.
func priceToModel(p *sdk.GetPrices200ResponsePrice) PriceModel {
	m := PriceModel{
		Id:                  convert.Int64ToType(p.Id),
		Name:                convert.StrToType(p.Name),
		Code:                convert.StrToType(p.Code),
		Active:              convert.BoolToType(p.Active),
		PriceType:           convert.StrToType(p.PriceType),
		PriceUnit:           convert.StrToType(p.PriceUnit),
		AdditionalPriceUnit: convert.StrToType(p.AdditionalPriceUnit.Get()),
		Price:               types.Float64PointerValue(p.Price.Get()),
		CustomPrice:         types.Float64PointerValue(p.CustomPrice.Get()),
		MarkupType:          convert.StrToType(p.MarkupType.Get()),
		Markup:              types.Float64PointerValue(p.Markup.Get()),
		MarkupPercent:       types.Float64PointerValue(p.MarkupPercent.Get()),
		Cost:                types.Float64PointerValue(p.Cost.Get()),
		Currency:            convert.StrToType(p.Currency),
		IncurCharges:        convert.StrToType(p.IncurCharges),
		Platform:            convert.StrToType(p.Platform.Get()),
		Software:            convert.StrToType(p.Software.Get()),
		CrossCloudApply:     types.BoolPointerValue(p.CrossCloudApply.Get()),
		VolumeTypeId:        types.Int64Null(),
		DatastoreId:         types.Int64Null(),
		TenantId:            types.Int64Null(),
	}

	if p.VolumeType != nil {
		m.VolumeTypeId = convert.Int64ToType(p.VolumeType.Id)
	}

	if p.Datastore != nil {
		m.DatastoreId = convert.Int64ToType(p.Datastore.Id)
	}

	if p.Account != nil {
		m.TenantId = convert.Int64ToType(p.Account.Id)
	}

	return m
}
