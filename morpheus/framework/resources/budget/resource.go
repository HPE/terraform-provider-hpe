package budget

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"

	"github.com/HPE/terraform-provider-hpe/morpheus/configure"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/clearable"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/errfmt"
	"github.com/HPE/terraform-provider-hpe/utils/cleanup"
	"github.com/HPE/terraform-provider-hpe/utils/schemadefaults"
)

var (
	_ resource.Resource                   = &budgetResource{}
	_ resource.ResourceWithConfigure      = &budgetResource{}
	_ resource.ResourceWithImportState    = &budgetResource{}
	_ resource.ResourceWithValidateConfig = &budgetResource{}
	_ resource.ResourceWithModifyPlan     = &budgetResource{}
)

// adoptionMarkers are the read-only attributes ModifyPlan may plan as unknown
// to make Terraform run the one-time update that records an adopted budget's
// configuration (see clearable.Adopt). No configuration can set them, so the
// update can always be planned; Update never sends them, and their values
// are read back.
var adoptionMarkers = []string{"total_cost", "average_cost"}

// ModifyPlan plans a clear for the forecast model when it is removed from the
// configuration after an apply recorded it as configured (see
// clearableAttributes). One the configuration never set, on a budget that
// was imported or is managed from before the attribute existed, is kept.
//
// A budget adopted without a change, by an import whose configuration
// matches it, has never been applied, so nothing records that its
// configuration sets the forecast model and a later removal would be left on
// the appliance. ModifyPlan plans one update for such a budget, which
// re-sends the values it already has and writes the record. An import whose
// configuration differs is an ordinary update, which applies the difference
// and writes the record itself.
func (r *budgetResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	// Nothing to clear or record on destroy or create.
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}

	_, diags := clearable.Plan(ctx, req, resp, clearableAttributes)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, diags = clearable.Adopt(ctx, req, resp, clearableAttributes, adoptionMarkers...)
	resp.Diagnostics.Append(diags...)
}

type budgetResource struct {
	configure.ResourceWithMorpheusConfigure
}

func NewResource() resource.Resource {
	return &budgetResource{}
}

func (r *budgetResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + "budget"
}

func (r *budgetResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = BudgetResourceSchema(ctx)
}

// ValidateConfig enforces the scope/associated_resource_id pairing: every scope
// other than "account" targets a specific entity and therefore requires an
// associated_resource_id, while the "account" scope targets the whole tenant and
// must not carry one.
func (r *budgetResource) ValidateConfig(
	ctx context.Context,
	req resource.ValidateConfigRequest,
	resp *resource.ValidateConfigResponse,
) {
	var config BudgetModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(validatePeriodChosen(&config)...)

	years, periodKnown, pdiags := validatePeriod(&config)
	resp.Diagnostics.Append(pdiags...)

	if periodKnown {
		resp.Diagnostics.Append(validateCostsCount(ctx, &config, years)...)
	}

	// Scope may be unknown (e.g. computed from another resource); skip until known.
	if config.Scope.IsUnknown() {
		return
	}
	// Scope is Optional+Computed with a schema default of "account" that is not
	// applied at ValidateConfig time; treat an omitted scope as that default so
	// the account guard still fires when only associated_resource_id is set.
	scope := "account"
	if !config.Scope.IsNull() {
		scope = config.Scope.ValueString()
	}

	if scope == "account" {
		if !config.AssociatedResourceId.IsNull() && !config.AssociatedResourceId.IsUnknown() {
			resp.Diagnostics.AddAttributeError(
				path.Root("associated_resource_id"),
				"Invalid attribute combination",
				"associated_resource_id must not be set when scope is 'account'. "+
					"The account scope targets the whole tenant. Remove associated_resource_id "+
					"or choose a group, cloud, or user scope.",
			)
		}

		return
	}

	if config.AssociatedResourceId.IsNull() {
		resp.Diagnostics.AddAttributeError(
			path.Root("associated_resource_id"),
			"Missing required attribute",
			fmt.Sprintf(
				"associated_resource_id is required when scope is '%s'. "+
					"Set it to the ID of the %s to scope the budget to.",
				scope, scope,
			),
		)
	}
}

func (r *budgetResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	client, err := r.NewClient(ctx)
	if err != nil {
		errfmt.DiagClientError(&resp.Diagnostics, err)

		return
	}

	var plan BudgetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	body := sdk.AddBudgetsRequestBudget{
		Name: plan.Name.ValueString(),
	}
	if !plan.Description.IsNull() {
		body.Description = plan.Description.ValueStringPointer()
	}
	if !plan.Year.IsNull() {
		body.Year = &sdk.AddBudgetsRequestBudgetYear{Int64: plan.Year.ValueInt64Pointer()}
	}
	if !plan.Interval.IsNull() {
		body.Interval = plan.Interval.ValueStringPointer()
	}
	if !plan.Scope.IsNull() {
		body.Scope = plan.Scope.ValueStringPointer()
	}
	if !plan.AssociatedResourceId.IsNull() {
		refID := plan.AssociatedResourceId.ValueInt64Pointer()
		switch plan.Scope.ValueString() {
		case "cloud":
			body.ScopeCloudId = refID
		case "group":
			body.ScopeGroupId = refID
		case "user":
			body.ScopeUserId = refID
		}
	}
	if !plan.Enabled.IsNull() {
		body.Enabled = plan.Enabled.ValueBoolPointer()
	}

	// The custom period: year is the string "custom" plus the dates.
	start, end, pdiags := customPeriod(plan)
	resp.Diagnostics.Append(pdiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if start != nil {
		body.StartDate, body.EndDate = start, end
		body.Year = &sdk.AddBudgetsRequestBudgetYear{String: customYearPtr()}
	}

	costs, cdiags := costsFromList(ctx, plan.Costs)
	resp.Diagnostics.Append(cdiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	body.Costs = costs

	if !plan.ForecastTypeId.IsNull() && !plan.ForecastTypeId.IsUnknown() {
		body.ForecastType = &sdk.AddBudgetsRequestBudgetForecastType{Id: plan.ForecastTypeId.ValueInt64()}
	}

	result, httpResp, err := client.BudgetsAPI.AddBudgets(ctx).AddBudgetsRequest(sdk.AddBudgetsRequest{
		Budget: body,
	}).Execute()
	if err := errfmt.CheckResponse(err, httpResp); err != nil {
		errfmt.DiagError(&resp.Diagnostics, errfmt.OpCreate, "budget", plan.Name.ValueString(), err, httpResp)

		return
	}

	if result.Budget == nil || result.Budget.Id == nil {
		resp.Diagnostics.AddError("API returned nil ID", "Budget ID is nil in the create response")

		return
	}

	id := *result.Budget.Id

	readResult, httpResp, err := client.BudgetsAPI.GetBudgets(ctx, id).Execute()
	if err := errfmt.CheckResponse(err, httpResp); err != nil {
		errfmt.DiagError(&resp.Diagnostics, errfmt.OpRead, "budget", plan.Name.ValueString(), err, httpResp)
		cleanup.TaintResourceState(ctx, cleanup.TaintResourceStateConfig{
			ResourceType: "budget",
			ResourceID:   id,
			StateWriter:  &resp.State,
			Diagnostics:  &resp.Diagnostics,
		})

		return
	}

	if readResult.Budget == nil {
		resp.Diagnostics.AddError("API returned nil", "Budget is nil in the response")

		return
	}
	mapGetResponseToModel(&plan, readResult.Budget)

	resp.Diagnostics.Append(clearable.Record(ctx, req.Config, resp.Private, clearableAttributes)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *budgetResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	client, err := r.NewClient(ctx)
	if err != nil {
		errfmt.DiagClientError(&resp.Diagnostics, err)

		return
	}

	var state BudgetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.Id.ValueInt64()

	result, httpResp, err := client.BudgetsAPI.GetBudgets(ctx, id).Execute()
	if errfmt.IsNotFound(httpResp) {
		resp.State.RemoveResource(ctx)

		return
	}
	if err := errfmt.CheckResponse(err, httpResp); err != nil {
		errfmt.DiagError(&resp.Diagnostics, errfmt.OpRead, "budget", "", err, httpResp)

		return
	}

	budget := result.Budget
	if budget == nil {
		resp.Diagnostics.AddError("API returned nil", "Budget is nil in the response")

		return
	}
	mapGetResponseToModel(&state, budget)

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)

	// Fill any schema-declared default the API omitted (null in state) so an
	// imported resource does not plan a change nobody made. MORPH-16192.
	resp.Diagnostics.Append(
		schemadefaults.Apply(ctx, BudgetResourceSchema(ctx), &resp.State)...,
	)
}

func (r *budgetResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	client, err := r.NewClient(ctx)
	if err != nil {
		errfmt.DiagClientError(&resp.Diagnostics, err)

		return
	}

	var plan BudgetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := plan.Id.ValueInt64()

	// Attributes removed from the configuration since the last apply, to be
	// cleared. Read before Record, below, overwrites what it reads.
	pending, pdiags := clearable.Compute(ctx, req.Config, req.State, req.Private, clearableAttributes)
	resp.Diagnostics.Append(pdiags...)
	if resp.Diagnostics.HasError() {
		return
	}

	body := sdk.UpdateBudgetsRequestBudget{
		Name: plan.Name.ValueString(),
	}
	clearable.NullableString(pending, "description", plan.Description, &body.Description)
	if !plan.Year.IsNull() {
		body.Year = &sdk.UpdateBudgetsRequestBudgetYear{Int64: plan.Year.ValueInt64Pointer()}
	}
	if !plan.Interval.IsNull() {
		body.Interval = plan.Interval.ValueStringPointer()
	}
	if !plan.Scope.IsNull() {
		body.Scope = plan.Scope.ValueStringPointer()
	}
	if !plan.AssociatedResourceId.IsNull() {
		refID := plan.AssociatedResourceId.ValueInt64Pointer()
		switch plan.Scope.ValueString() {
		case "cloud":
			body.ScopeCloudId = refID
		case "group":
			body.ScopeGroupId = refID
		case "user":
			body.ScopeUserId = refID
		}
	}
	if !plan.Enabled.IsNull() {
		body.Enabled = plan.Enabled.ValueBoolPointer()
	}

	start, end, pdiags := customPeriod(plan)
	resp.Diagnostics.Append(pdiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if start != nil {
		body.StartDate, body.EndDate = start, end
		body.Year = &sdk.UpdateBudgetsRequestBudgetYear{String: customYearPtr()}
	}

	costs, cdiags := costsFromList(ctx, plan.Costs)
	resp.Diagnostics.Append(cdiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	body.Costs = costs

	// forecast_type_id: set, or cleared with an explicit null when removed.
	switch {
	case !plan.ForecastTypeId.IsNull() && !plan.ForecastTypeId.IsUnknown():
		body.ForecastType = &sdk.UpdateBudgetsRequestBudgetForecastType{Id: plan.ForecastTypeId.ValueInt64()}
	case pending.Clears("forecast_type_id"):
		body.AdditionalProperties = map[string]interface{}{"forecastType": nil}
	}

	_, httpResp, err := client.BudgetsAPI.UpdateBudgets(ctx, id).UpdateBudgetsRequest(sdk.UpdateBudgetsRequest{
		Budget: body,
	}).Execute()
	if err := errfmt.CheckResponse(err, httpResp); err != nil {
		errfmt.DiagError(&resp.Diagnostics, errfmt.OpUpdate, "budget", plan.Name.ValueString(), err, httpResp)

		return
	}

	readResult, httpResp, err := client.BudgetsAPI.GetBudgets(ctx, id).Execute()
	if err := errfmt.CheckResponse(err, httpResp); err != nil {
		errfmt.DiagError(&resp.Diagnostics, errfmt.OpRead, "budget", plan.Name.ValueString(), err, httpResp)

		return
	}

	if readResult.Budget == nil {
		resp.Diagnostics.AddError("API returned nil", "Budget is nil in the response")

		return
	}
	mapGetResponseToModel(&plan, readResult.Budget)

	resp.Diagnostics.Append(clearable.Record(ctx, req.Config, resp.Private, clearableAttributes)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *budgetResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	client, err := r.NewClient(ctx)
	if err != nil {
		errfmt.DiagClientError(&resp.Diagnostics, err)

		return
	}

	var state BudgetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.Id.ValueInt64()

	result, httpResp, err := client.BudgetsAPI.RemoveBudgets(ctx, id).Execute()
	if err := errfmt.CheckDeleted(result, err, httpResp); err != nil {
		errfmt.DiagError(&resp.Diagnostics, errfmt.OpDelete, "budget", "", err, httpResp)

		return
	}
}

func (r *budgetResource) ImportState(
	ctx context.Context,
	req resource.ImportStateRequest,
	resp *resource.ImportStateResponse,
) {
	id, err := strconv.ParseInt(req.ID, 10, 64)
	if err != nil {
		resp.Diagnostics.AddError("Invalid ID", fmt.Sprintf("Could not parse ID %q as integer: %s", req.ID, err))

		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}

func mapGetResponseToModel(model *BudgetModel, b *sdk.GetBudgets200ResponseAllOfBudget) {
	if b.Id != nil {
		model.Id = types.Int64Value(*b.Id)
	}
	if b.Name != nil {
		model.Name = types.StringValue(*b.Name)
	}
	if v := b.Description.Get(); v != nil {
		model.Description = types.StringValue(*v)
	} else {
		model.Description = types.StringNull()
	}
	if b.Interval != nil {
		model.Interval = types.StringValue(*b.Interval)
	}
	if b.RefScope != nil {
		model.Scope = types.StringValue(*b.RefScope)
	}
	// The API round-trips the scoped entity as a single refScope/refId pair;
	// map the id back onto associated_resource_id. Account scope has no id.
	model.AssociatedResourceId = types.Int64Null()
	if b.RefScope != nil && b.RefId != nil {
		switch *b.RefScope {
		case "cloud", "group", "user":
			model.AssociatedResourceId = types.Int64Value(*b.RefId)
		}
	}
	if b.Enabled != nil {
		model.Enabled = types.BoolValue(*b.Enabled)
	}
	// year reads back as the calendar year, or "custom" for an explicit
	// period, in which case the dates are the configuration and year is null.
	model.Year = types.Int64Null()
	model.StartDate = types.StringNull()
	model.EndDate = types.StringNull()
	if b.Year != nil {
		if *b.Year == customYear {
			if b.StartDate != nil {
				model.StartDate = types.StringValue(b.StartDate.UTC().Format(dateLayout))
			}
			if b.EndDate != nil {
				model.EndDate = types.StringValue(b.EndDate.UTC().Format(dateLayout))
			}
		} else if v, err := strconv.ParseInt(*b.Year, 10, 64); err == nil {
			model.Year = types.Int64Value(v)
		}
	}

	// The amounts the period has intervals for. Shortening a monthly custom
	// period leaves one amount too many on the appliance (it keeps the period
	// just past the new end), which would read back as 13 amounts for a
	// twelve-month budget; anything beyond the period's intervals is dropped.
	amounts := b.Costs
	if n, ok := periodIntervals(b); ok && len(amounts) > n {
		amounts = amounts[:n]
	}

	costs := make([]attr.Value, 0, len(amounts))
	for _, c := range amounts {
		costs = append(costs, types.Float64Value(c))
	}
	model.Costs = types.ListValueMust(types.Float64Type, costs)

	model.ForecastTypeId = types.Int64Null()
	if b.ForecastType != nil && b.ForecastType.Id != nil {
		model.ForecastTypeId = types.Int64Value(*b.ForecastType.Id)
	}

	model.Currency = types.StringPointerValue(b.Currency)
	model.TotalCost = types.Float64PointerValue(b.TotalCost.Get())
	model.AverageCost = types.Float64PointerValue(b.AverageCost)
}

// periodIntervals is the number of intervals the budget's period has: one,
// four or twelve per year by interval, for the one year of a calendar-year
// budget or the whole years of a custom period. False when the response does
// not say enough to tell.
func periodIntervals(b *sdk.GetBudgets200ResponseAllOfBudget) (int, bool) {
	perYear := 1

	if b.Interval != nil {
		switch *b.Interval {
		case "month":
			perYear = 12
		case "quarter":
			perYear = 4
		case "", "year":
		default:
			return 0, false
		}
	}

	if b.Year == nil || *b.Year != customYear {
		return perYear, true
	}

	if b.StartDate == nil || b.EndDate == nil {
		return 0, false
	}

	start, end := b.StartDate.UTC(), b.EndDate.UTC()

	months := (end.Year()-start.Year())*12 + int(end.Month()) - int(start.Month()) + 1
	if months < 12 || months%12 != 0 {
		return 0, false
	}

	return perYear * months / 12, true
}

const (
	// customYear is the API's year value for a budget with an explicit period.
	customYear = "custom"
	// dateLayout is the form start_date and end_date take.
	dateLayout = "2006-01-02"
)

// customPeriod returns the custom period's bounds from the plan, or nils when
// the budget follows a calendar year. The end date is sent as the start of its
// day; the appliance extends it to the end of that month.
func customPeriod(plan BudgetModel) (start, end *time.Time, diags diag.Diagnostics) {
	if plan.StartDate.IsNull() || plan.StartDate.IsUnknown() || plan.EndDate.IsNull() || plan.EndDate.IsUnknown() {
		return nil, nil, diags
	}

	s, err := time.Parse(dateLayout, plan.StartDate.ValueString())
	if err != nil {
		diags.AddAttributeError(path.Root("start_date"), "Invalid date", err.Error())

		return nil, nil, diags
	}

	e, err := time.Parse(dateLayout, plan.EndDate.ValueString())
	if err != nil {
		diags.AddAttributeError(path.Root("end_date"), "Invalid date", err.Error())

		return nil, nil, diags
	}

	return &s, &e, diags
}

// costsFromList converts the configured amounts; nil when unset or unknown, so
// the request leaves them out and the appliance keeps or zeroes them.
func costsFromList(ctx context.Context, l types.List) ([]float64, diag.Diagnostics) {
	if l.IsNull() || l.IsUnknown() {
		return nil, nil
	}

	var costs []float64
	diags := l.ElementsAs(ctx, &costs, false)

	return costs, diags
}

// validatePeriodChosen requires the budget's period to be configured: year, or
// start_date and end_date (the schema refuses both together). With neither,
// Morpheus gives a new budget the current calendar year and keeps an existing
// budget's period, and either way the period it reads back is not the null the
// plan carries, so the apply would fail as an inconsistent result. Nothing is
// reported while any of the three is unknown.
func validatePeriodChosen(config *BudgetModel) diag.Diagnostics {
	var diags diag.Diagnostics

	if config.Year.IsUnknown() || config.StartDate.IsUnknown() || config.EndDate.IsUnknown() {
		return diags
	}

	if config.Year.IsNull() && config.StartDate.IsNull() && config.EndDate.IsNull() {
		diags.AddAttributeError(path.Root("year"), "Missing budget period",
			"Set year for a budget that follows a calendar year, or start_date and end_date for a custom period "+
				"of 1, 2 or 3 whole years. A budget always has a period on the appliance, so one that is not "+
				"configured cannot be kept in step with it; to keep an existing budget's period, set the one it has.")
	}

	return diags
}

// validatePeriod checks a custom period, whether or not costs are set. Each
// date that is known must be a real calendar date (the schema's pattern also
// accepts 2027-02-30), so an impossible one is refused at plan time rather
// than during apply. With both dates known the period must span exactly 1, 2
// or 3 whole years, start on the first day of a month and end on the last day
// of one. The appliance extends the end of a custom period to the end of its
// month, so any other end day would read back as a different date; it keeps a
// mid-month start as given but lays the intervals out from the following
// month, so the budget would cover a different period than the one configured.
//
// It returns the number of years the period covers (1 for a calendar year),
// and false when that is not yet known or the period is invalid.
func validatePeriod(config *BudgetModel) (years int64, known bool, diags diag.Diagnostics) {
	s, sOK := parsePeriodDate(config.StartDate, "start_date", &diags)
	e, eOK := parsePeriodDate(config.EndDate, "end_date", &diags)

	if config.StartDate.IsUnknown() || config.EndDate.IsUnknown() {
		return 0, false, diags
	}

	if config.StartDate.IsNull() && config.EndDate.IsNull() {
		return 1, true, diags
	}

	// A date that is missing (the schema reports that each requires the
	// other) or not a date (reported above, or by the format validators).
	if !sOK || !eOK {
		return 0, false, diags
	}

	months := (e.Year()-s.Year())*12 + int(e.Month()) - int(s.Month()) + 1
	if months%12 != 0 || months < 12 || months > 36 {
		diags.AddAttributeError(path.Root("end_date"), "Invalid budget period",
			fmt.Sprintf("start_date to end_date spans %d months; a custom period must be exactly 1, 2 or 3 whole years (12, 24 or 36 months).", months))

		return 0, false, diags
	}

	valid := true

	if s.Day() != 1 {
		firstDay := s.AddDate(0, 0, 1-s.Day())

		diags.AddAttributeError(path.Root("start_date"), "Invalid budget period",
			fmt.Sprintf("start_date %s is not the first day of its month. The appliance lays a custom period out in whole months and would start the budget's intervals the month after; give %s.",
				s.Format(dateLayout), firstDay.Format(dateLayout)))

		valid = false
	}

	if lastDay := e.AddDate(0, 1, -e.Day()); !e.Equal(lastDay) {
		diags.AddAttributeError(path.Root("end_date"), "Invalid budget period",
			fmt.Sprintf("end_date %s is not the last day of its month. The appliance extends a custom period to the end of the month, so it would be stored as %s; give %s.",
				e.Format(dateLayout), lastDay.Format(dateLayout), lastDay.Format(dateLayout)))

		valid = false
	}

	if !valid {
		return 0, false, diags
	}

	return int64(months / 12), true, diags
}

// periodDatePattern is the form the schema requires of start_date and
// end_date; a value that does not match is reported by the schema.
var periodDatePattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// parsePeriodDate parses a configured period date. It reports false, with no
// diagnostic, for a date that is null, unknown or not in the form the schema
// requires, and false with an error for one in that form that is not a real
// calendar date.
func parsePeriodDate(value types.String, attribute string, diags *diag.Diagnostics) (time.Time, bool) {
	if value.IsNull() || value.IsUnknown() || !periodDatePattern.MatchString(value.ValueString()) {
		return time.Time{}, false
	}

	parsed, err := time.Parse(dateLayout, value.ValueString())
	if err != nil {
		diags.AddAttributeError(path.Root(attribute), "Invalid date",
			fmt.Sprintf("%s %q is not a calendar date.", attribute, value.ValueString()))

		return time.Time{}, false
	}

	return parsed, true
}

// validateCostsCount checks, when everything it needs is known, that the
// number of amounts matches the period (years, from validatePeriod) and
// interval: one per year, four per year for quarter, twelve per year for
// month. The appliance writes only the intervals it is sent an amount for: it
// silently drops surplus amounts, and on an update it leaves every interval it
// was not sent as it was, so a shorter list would read back with the old
// amounts still in it. The mismatch is reported here instead.
//
// A single amount is therefore accepted only where the period has a single
// interval (a one-year budget with yearly intervals). It is not a total spread
// over the intervals: sent for a monthly budget it would set the first month
// and nothing else.
func validateCostsCount(_ context.Context, config *BudgetModel, years int64) diag.Diagnostics {
	var diags diag.Diagnostics

	if config.Costs.IsNull() || config.Costs.IsUnknown() || config.Interval.IsUnknown() {
		return diags
	}

	for i, e := range config.Costs.Elements() {
		if e.IsUnknown() {
			return diags
		}

		if e.IsNull() {
			diags.AddAttributeError(path.Root("costs").AtListIndex(i), "Missing budget amount",
				fmt.Sprintf("costs[%d] is null. Every interval needs an amount; use 0 for an interval with no budget.", i))

			return diags
		}
	}

	perYear := int64(1)
	switch interval := config.Interval.ValueString(); interval {
	case "quarter":
		perYear = 4
	case "month":
		perYear = 12
	case "", "year":
	default:
		return diags // the interval validator reports it
	}

	want := perYear * years
	got := int64(len(config.Costs.Elements()))
	if got == want {
		return diags
	}

	interval := config.Interval.ValueString()
	if interval == "" {
		interval = "year"
	}

	detail := fmt.Sprintf("costs has %d amount(s); the period has %d interval(s) (%d year(s) in %s intervals). "+
		"Give one amount per interval, in interval order.", got, want, years, interval)
	if got == 1 {
		detail += " A single amount is not spread over the intervals: Morpheus would apply it to the first " +
			"interval only. For the same amount in every interval, repeat it; for one amount for the whole " +
			"year, use interval = \"year\"."
	}

	diags.AddAttributeError(path.Root("costs"), "Wrong number of budget amounts", detail)

	return diags
}

// customYearPtr is customYear as the request's year variant takes it.
func customYearPtr() *string {
	v := customYear

	return &v
}
