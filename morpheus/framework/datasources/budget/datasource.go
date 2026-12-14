// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package budget

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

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
	summary = "read budget data source"

	// ErrorNoBudgetFound is returned when no budget matches the lookup.
	ErrorNoBudgetFound = "no budget found"
	// ErrorMultipleBudgets is returned when a name matches more than one budget.
	ErrorMultipleBudgets = "multiple budgets found with the same name; use id"
	// ErrorNoValidSearchTerms is returned when neither id nor name is set.
	ErrorNoValidSearchTerms = "either id or name must be set"

	// customYear is the API's year value for a budget with an explicit period.
	customYear = "custom"
	// dateLayout is the form the date attributes take.
	dateLayout = "2006-01-02"
)

var _ datasource.DataSource = &DataSource{}

// NewDataSource returns the budget data source.
func NewDataSource() datasource.DataSource {
	return &DataSource{}
}

// DataSource reads one budget by id or name.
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
	resp.TypeName = req.ProviderTypeName + "_budget"
}

// Schema defines the schema for the data source.
func (d *DataSource) Schema(
	ctx context.Context,
	_ datasource.SchemaRequest,
	resp *datasource.SchemaResponse,
) {
	resp.Schema = BudgetDataSourceSchema(ctx)
}

func getBudgetByID(
	ctx context.Context,
	id int64,
	apiClient *sdk.APIClient,
) (*sdk.GetBudgets200ResponseAllOfBudget, error) {
	rs, hresp, err := apiClient.BudgetsAPI.GetBudgets(ctx, id).Execute()
	if rs == nil || err != nil || hresp == nil || hresp.StatusCode != http.StatusOK {
		if hresp != nil && hresp.StatusCode == http.StatusNotFound {
			return nil, errors.New(ErrorNoBudgetFound)
		}

		return nil, fmt.Errorf("GET failed for budget %d: %s", id, providererrors.ErrMsg(err, hresp))
	}

	if rs.Budget == nil {
		return nil, errors.New(ErrorNoBudgetFound)
	}

	return rs.Budget, nil
}

// getBudgetByName lists every page of budgets with the API's name filter and
// keeps the exact matches; exactly one must remain. Reading every page means
// a match, or a duplicate, beyond the first page is not missed.
func getBudgetByName(
	ctx context.Context,
	name string,
	apiClient *sdk.APIClient,
) (*sdk.GetBudgets200ResponseAllOfBudget, error) {
	budgets, err := paging.Collect(ctx, func(
		ctx context.Context,
		offset, max int64,
	) ([]sdk.ListBudgets200ResponseAllOfBudgetsInner, int64, error) {
		rs, hresp, err := apiClient.BudgetsAPI.ListBudgets(ctx).Name(name).Max(max).Offset(offset).Execute()
		if rs == nil || err != nil || hresp == nil || hresp.StatusCode != http.StatusOK {
			return nil, 0, fmt.Errorf("LIST failed for budget %q: %s", name, providererrors.ErrMsg(err, hresp))
		}

		total := int64(0)
		if rs.Meta != nil && rs.Meta.Total != nil {
			total = *rs.Meta.Total
		}

		return rs.Budgets, total, nil
	})
	if err != nil {
		return nil, err
	}

	var ids []int64

	for i := range budgets {
		b := &budgets[i]
		// A record can be served twice when rows move between pages mid-walk.
		if b.Name != nil && *b.Name == name && b.Id != nil && !slices.Contains(ids, *b.Id) {
			ids = append(ids, *b.Id)
		}
	}

	switch len(ids) {
	case 0:
		return nil, errors.New(ErrorNoBudgetFound)
	case 1:
		return getBudgetByID(ctx, ids[0], apiClient)
	default:
		slices.Sort(ids)

		parts := make([]string, 0, len(ids))
		for _, id := range ids {
			parts = append(parts, strconv.FormatInt(id, 10))
		}

		return nil, fmt.Errorf("%s: ids %s are named %q", ErrorMultipleBudgets, strings.Join(parts, ", "), name)
	}
}

func getBudget(
	ctx context.Context,
	data BudgetModel,
	apiClient *sdk.APIClient,
) (*sdk.GetBudgets200ResponseAllOfBudget, error) {
	switch {
	case !data.Id.IsNull() && !data.Id.IsUnknown():
		return getBudgetByID(ctx, data.Id.ValueInt64(), apiClient)
	case !data.Name.IsNull() && !data.Name.IsUnknown():
		return getBudgetByName(ctx, data.Name.ValueString(), apiClient)
	default:
		return nil, errors.New(ErrorNoValidSearchTerms)
	}
}

// Read looks the budget up and maps it onto the model.
func (d *DataSource) Read(
	ctx context.Context,
	req datasource.ReadRequest,
	resp *datasource.ReadResponse,
) {
	var data BudgetModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	apiClient, err := d.NewClient(ctx)
	if err != nil {
		resp.Diagnostics.AddError(summary, "could not create sdk client")

		return
	}

	b, err := getBudget(ctx, data, apiClient)
	if err != nil {
		resp.Diagnostics.AddError(summary, err.Error())

		return
	}

	model, diags := budgetToModel(ctx, b)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

// budgetToModel maps the API's budget onto the data source model.
func budgetToModel(ctx context.Context, b *sdk.GetBudgets200ResponseAllOfBudget) (BudgetModel, diag.Diagnostics) {
	var diags diag.Diagnostics

	m := BudgetModel{
		Id:                     convert.Int64ToType(b.Id),
		Name:                   convert.StrToType(b.Name),
		Description:            convert.StrToType(b.Description.Get()),
		Enabled:                convert.BoolToType(b.Enabled),
		Scope:                  convert.StrToType(b.RefScope),
		AssociatedResourceName: convert.StrToType(b.RefName),
		Interval:               convert.StrToType(b.Interval),
		Currency:               convert.StrToType(b.Currency),
		TotalCost:              types.Float64PointerValue(b.TotalCost.Get()),
		AverageCost:            types.Float64PointerValue(b.AverageCost),
		IsFiscal:               convert.BoolToType(b.IsFiscal),
		Timezone:               convert.StrToType(b.Timezone),
		CreatedByName:          convert.StrToType(b.CreatedByName),
		DateCreated:            convert.TimeToType(b.DateCreated),
		LastUpdated:            convert.TimeToType(b.LastUpdated),
		StartDate:              dateOnly(b.StartDate),
		EndDate:                dateOnly(b.EndDate),
		Year:                   types.Int64Null(),
		AssociatedResourceId:   types.Int64Null(),
		ForecastTypeId:         types.Int64Null(),
		ForecastTypeName:       types.StringNull(),
	}

	// The account scope has no target; the others are the refId.
	if b.RefScope != nil && *b.RefScope != "account" {
		m.AssociatedResourceId = convert.Int64ToType(b.RefId)
	}

	// year is the calendar year, or "custom" for an explicit period.
	if b.Year != nil && *b.Year != customYear {
		if v, err := strconv.ParseInt(*b.Year, 10, 64); err == nil {
			m.Year = types.Int64Value(v)
		}
	}

	if b.ForecastType != nil {
		m.ForecastTypeId = convert.Int64ToType(b.ForecastType.Id)
		m.ForecastTypeName = convert.StrToType(b.ForecastType.Name)
	}

	costs := make([]attr.Value, 0, len(b.Costs))
	for _, c := range b.Costs {
		costs = append(costs, types.Float64Value(c))
	}

	m.Costs = types.ListValueMust(types.Float64Type, costs)

	intervals, idiags := intervalsToList(ctx, b.Stats)
	diags.Append(idiags...)
	m.Intervals = intervals

	return m, diags
}

// intervalsToList maps the appliance's per-interval statistics; an empty list
// when the budget has none.
func intervalsToList(ctx context.Context, stats *sdk.GetBudgets200ResponseAllOfBudgetStats) (types.List, diag.Diagnostics) {
	var diags diag.Diagnostics

	elemType := IntervalsValue{}.Type(ctx)

	if stats == nil {
		return types.ListValueMust(elemType, []attr.Value{}), diags
	}

	values := make([]attr.Value, 0, len(stats.Intervals))

	for i := range stats.Intervals {
		iv := &stats.Intervals[i]

		v, d := NewIntervalsValue(IntervalsValue{}.AttributeTypes(ctx), map[string]attr.Value{
			"index":      convert.Int64ToType(iv.Index),
			"start_date": dateOnly(iv.StartDate),
			"end_date":   dateOnly(iv.EndDate),
			"budget":     types.Float64PointerValue(iv.Budget),
			"cost":       types.Float64PointerValue(iv.Cost),
		})
		diags.Append(d...)

		values = append(values, v)
	}

	list, d := types.ListValue(elemType, values)
	diags.Append(d...)

	return list, diags
}

// dateOnly renders an API timestamp as its UTC date, the form the resource's
// start_date and end_date take; null when absent.
func dateOnly(t *time.Time) types.String {
	if t == nil {
		return types.StringNull()
	}

	return types.StringValue(t.UTC().Format(dateLayout))
}
