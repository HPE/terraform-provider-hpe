// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package priceset

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/configure"
	providererrors "github.com/HPE/terraform-provider-hpe/morpheus/utils/errfmt"
	"github.com/HPE/terraform-provider-hpe/utils/convert"
	"github.com/HPE/terraform-provider-hpe/utils/paging"
)

const (
	summary = "read price set data source"

	// ErrorNoPriceSetFound is returned when no price set matches the lookup.
	ErrorNoPriceSetFound = "no price set found"
	// ErrorMultiplePriceSets is returned when a name or code matches more than one price set;
	// the error names the ids that matched.
	ErrorMultiplePriceSets = "multiple price sets found; use id"
	// ErrorNoValidSearchTerms is returned when none of id, name and code is set.
	ErrorNoValidSearchTerms = "one of id, name or code must be set"
)

var _ datasource.DataSource = &DataSource{}

// NewDataSource returns the price set data source.
func NewDataSource() datasource.DataSource {
	return &DataSource{}
}

// DataSource reads one price set by id, name or code.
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
	resp.TypeName = req.ProviderTypeName + "_price_set"
}

// Schema defines the schema for the data source.
func (d *DataSource) Schema(
	ctx context.Context,
	_ datasource.SchemaRequest,
	resp *datasource.SchemaResponse,
) {
	resp.Schema = PriceSetDataSourceSchema(ctx)
}

func getPriceSetByID(
	ctx context.Context,
	id int64,
	apiClient *sdk.APIClient,
) (*sdk.GetPriceSets200ResponsePriceSet, error) {
	rs, hresp, err := apiClient.PriceSetsAPI.GetPriceSets(ctx, id).Execute()
	if rs == nil || err != nil || hresp == nil || hresp.StatusCode != http.StatusOK {
		if hresp != nil && hresp.StatusCode == http.StatusNotFound {
			return nil, errors.New(ErrorNoPriceSetFound)
		}

		return nil, fmt.Errorf("GET failed for price set %d: %s", id, providererrors.ErrMsg(err, hresp))
	}

	if rs.PriceSet == nil {
		return nil, errors.New(ErrorNoPriceSetFound)
	}

	return rs.PriceSet, nil
}

// getPriceSetByFilter lists every page of price sets with the API's name or
// code filter, keeps the exact matches and requires exactly one. Reading every
// page means a match, or a duplicate, beyond the first page is not missed.
//
// Inactive price sets are listed too, but an active match is preferred: deleting
// a price set only deactivates it, so a name or code is routinely shared by one
// active price set and the deactivated ones it replaced, and the lookup must
// resolve to the active one as it always has. An inactive price set is returned
// only when no active one matches, so a price set that has been deactivated can
// still be read by name.
func getPriceSetByFilter(
	ctx context.Context,
	name, code string,
	apiClient *sdk.APIClient,
) (*sdk.GetPriceSets200ResponsePriceSet, error) {
	priceSets, err := paging.Collect(ctx, func(
		ctx context.Context,
		offset, max int64,
	) ([]sdk.ListPriceSets200ResponseAllOfPriceSetsInner, int64, error) {
		req := apiClient.PriceSetsAPI.ListPriceSets(ctx).IncludeInactive(true).Max(max).Offset(offset)
		if name != "" {
			req = req.Name(name)
		} else {
			req = req.Code(code)
		}

		rs, hresp, err := req.Execute()
		if rs == nil || err != nil || hresp == nil || hresp.StatusCode != http.StatusOK {
			return nil, 0, fmt.Errorf("LIST failed for price set %s: %s", lookupTerm(name, code), providererrors.ErrMsg(err, hresp))
		}

		total := int64(0)
		if rs.Meta != nil && rs.Meta.Total != nil {
			total = *rs.Meta.Total
		}

		return rs.PriceSets, total, nil
	})
	if err != nil {
		return nil, err
	}

	var active, inactive []int64

	for i := range priceSets {
		ps := &priceSets[i]
		// A record can be served twice when rows move between pages mid-walk.
		if ps.Id == nil || slices.Contains(active, *ps.Id) || slices.Contains(inactive, *ps.Id) {
			continue
		}

		if (name != "" && ps.Name != nil && *ps.Name == name) || (code != "" && ps.Code != nil && *ps.Code == code) {
			// Only an explicit active: false counts as inactive.
			if ps.Active != nil && !*ps.Active {
				inactive = append(inactive, *ps.Id)
			} else {
				active = append(active, *ps.Id)
			}
		}
	}

	ids := active
	if len(ids) == 0 {
		ids = inactive
	}

	switch len(ids) {
	case 0:
		return nil, errors.New(ErrorNoPriceSetFound)
	case 1:
		return getPriceSetByID(ctx, ids[0], apiClient)
	default:
		return nil, fmt.Errorf("%s: ids %s match %s", ErrorMultiplePriceSets, joinIDs(ids), lookupTerm(name, code))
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

func getPriceSet(
	ctx context.Context,
	data PriceSetModel,
	apiClient *sdk.APIClient,
) (*sdk.GetPriceSets200ResponsePriceSet, error) {
	switch {
	case !data.Id.IsNull() && !data.Id.IsUnknown():
		return getPriceSetByID(ctx, data.Id.ValueInt64(), apiClient)
	case !data.Name.IsNull() && !data.Name.IsUnknown():
		return getPriceSetByFilter(ctx, data.Name.ValueString(), "", apiClient)
	case !data.Code.IsNull() && !data.Code.IsUnknown():
		return getPriceSetByFilter(ctx, "", data.Code.ValueString(), apiClient)
	default:
		return nil, errors.New(ErrorNoValidSearchTerms)
	}
}

// Read looks the price set up and maps it onto the model.
func (d *DataSource) Read(
	ctx context.Context,
	req datasource.ReadRequest,
	resp *datasource.ReadResponse,
) {
	var data PriceSetModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	apiClient, err := d.NewClient(ctx)
	if err != nil {
		resp.Diagnostics.AddError(summary, "could not create sdk client")

		return
	}

	ps, err := getPriceSet(ctx, data, apiClient)
	if err != nil {
		resp.Diagnostics.AddError(summary, err.Error())

		return
	}

	model, diags := priceSetToModel(ctx, ps)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

// priceSetToModel maps the API's price set, with its prices, onto the model.
func priceSetToModel(ctx context.Context, ps *sdk.GetPriceSets200ResponsePriceSet) (PriceSetModel, diag.Diagnostics) {
	var diags diag.Diagnostics

	m := PriceSetModel{
		Id:             convert.Int64ToType(ps.Id),
		Name:           convert.StrToType(ps.Name),
		Code:           convert.StrToType(ps.Code),
		Active:         convert.BoolToType(ps.Active),
		PriceUnit:      convert.StrToType(ps.PriceUnit),
		Type:           convert.StrToType(ps.Type),
		RegionCode:     convert.StrToType(ps.RegionCode.Get()),
		SystemCreated:  convert.BoolToType(ps.SystemCreated),
		CloudId:        types.Int64Null(),
		ResourcePoolId: types.Int64Null(),
		TenantId:       types.Int64Null(),
	}

	if ps.Zone != nil {
		m.CloudId = convert.Int64ToType(ps.Zone.Id)
	}

	if ps.ZonePool != nil {
		m.ResourcePoolId = convert.Int64ToType(ps.ZonePool.Id)
	}

	if ps.Account != nil {
		m.TenantId = convert.Int64ToType(ps.Account.Id)
	}

	prices := make([]attr.Value, 0, len(ps.Prices))

	for i := range ps.Prices {
		p := &ps.Prices[i]

		volumeTypeID := types.Int64Null()
		if p.VolumeType != nil {
			volumeTypeID = convert.Int64ToType(p.VolumeType.Id)
		}

		datastoreID := types.Int64Null()
		if p.Datastore != nil {
			datastoreID = convert.Int64ToType(p.Datastore.Id)
		}

		tenantID := types.Int64Null()
		if p.Account != nil {
			tenantID = convert.Int64ToType(p.Account.Id)
		}

		v, d := NewPricesValue(PricesValue{}.AttributeTypes(ctx), map[string]attr.Value{
			"id":                    convert.Int64ToType(p.Id),
			"name":                  convert.StrToType(p.Name),
			"code":                  convert.StrToType(p.Code),
			"active":                convert.BoolToType(p.Active),
			"price_type":            convert.StrToType(p.PriceType),
			"price_unit":            convert.StrToType(p.PriceUnit),
			"additional_price_unit": convert.StrToType(p.AdditionalPriceUnit.Get()),
			"price":                 types.Float64PointerValue(p.Price.Get()),
			"custom_price":          types.Float64PointerValue(p.CustomPrice.Get()),
			"markup_type":           convert.StrToType(p.MarkupType.Get()),
			"markup":                types.Float64PointerValue(p.Markup.Get()),
			"markup_percent":        types.Float64PointerValue(p.MarkupPercent.Get()),
			"cost":                  types.Float64PointerValue(p.Cost.Get()),
			"currency":              convert.StrToType(p.Currency.Get()),
			"incur_charges":         convert.StrToType(p.IncurCharges),
			"platform":              convert.StrToType(p.Platform.Get()),
			"software":              convert.StrToType(p.Software.Get()),
			"cross_cloud_apply":     types.BoolPointerValue(p.CrossCloudApply.Get()),
			"volume_type_id":        volumeTypeID,
			"datastore_id":          datastoreID,
			"tenant_id":             tenantID,
		})
		diags.Append(d...)

		prices = append(prices, v)
	}

	set, d := types.SetValue(PricesValue{}.Type(ctx), prices)
	diags.Append(d...)
	m.Prices = set

	return m, diags
}
