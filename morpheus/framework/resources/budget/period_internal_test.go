// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package budget

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
)

func periodConfig(start, end string) *BudgetModel {
	return &BudgetModel{
		StartDate: types.StringValue(start),
		EndDate:   types.StringValue(end),
		Interval:  types.StringValue("quarter"),
		Costs:     types.ListNull(types.Float64Type),
	}
}

// TestUnitValidatePeriod pins the custom period check: it runs whether or not
// costs are set, counts whole years, and refuses a start the appliance would
// lay out a month late, an end it would move to the end of its month, and a
// date that is not on the calendar.
func TestUnitValidatePeriod(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		start, end string
		wantYears  int64
		wantError  string
	}{
		{name: "one year", start: "2027-01-01", end: "2027-12-31", wantYears: 1},
		{name: "two years off the calendar", start: "2027-07-01", end: "2029-06-30", wantYears: 2},
		{name: "three years", start: "2027-04-01", end: "2030-03-31", wantYears: 3},
		{name: "leap february", start: "2027-03-01", end: "2028-02-29", wantYears: 1},
		{name: "common february", start: "2026-03-01", end: "2027-02-28", wantYears: 1},
		{name: "ends mid-month", start: "2027-07-01", end: "2029-06-15", wantError: "would be stored as 2029-06-30"},
		{name: "ends a day early in a leap february", start: "2027-03-01", end: "2028-02-28", wantError: "would be stored as 2028-02-29"},
		{name: "ends on the first", start: "2027-01-01", end: "2027-12-01", wantError: "would be stored as 2027-12-31"},
		{name: "eleven months", start: "2027-01-01", end: "2027-11-30", wantError: "spans 11 months"},
		{name: "four years", start: "2027-01-01", end: "2030-12-31", wantError: "spans 48 months"},
		{name: "starts mid-month", start: "2027-01-15", end: "2027-12-31", wantError: "start_date 2027-01-15 is not the first day"},
		{name: "starts on the last day", start: "2027-01-31", end: "2027-12-31", wantError: "give 2027-01-01"},
		{name: "impossible end date", start: "2027-03-01", end: "2028-02-30", wantError: `end_date "2028-02-30" is not a calendar date`},
		{name: "impossible start", start: "2027-02-30", end: "2028-01-31", wantError: `start_date "2027-02-30" is not a calendar date`},
		{name: "month thirteen", start: "2027-13-01", end: "2027-12-31", wantError: `start_date "2027-13-01" is not a calendar date`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Costs are unset: the period is checked all the same.
			years, known, diags := validatePeriod(periodConfig(tc.start, tc.end))

			if tc.wantError != "" {
				if !diags.HasError() || !strings.Contains(diags.Errors()[0].Detail(), tc.wantError) {
					t.Fatalf("got diagnostics %v, want an error containing %q", diags, tc.wantError)
				}

				if known {
					t.Errorf("an invalid period reported %d known year(s)", years)
				}

				return
			}

			if diags.HasError() {
				t.Fatalf("unexpected error: %v", diags)
			}

			if !known || years != tc.wantYears {
				t.Errorf("got %d year(s) (known %v), want %d", years, known, tc.wantYears)
			}
		})
	}
}

// TestUnitValidatePeriodDefers pins that nothing is reported until both dates
// are known, and that a budget without dates is a single calendar year.
func TestUnitValidatePeriodDefers(t *testing.T) {
	t.Parallel()

	calendar := &BudgetModel{StartDate: types.StringNull(), EndDate: types.StringNull()}
	if years, known, diags := validatePeriod(calendar); diags.HasError() || !known || years != 1 {
		t.Errorf("calendar year: got %d year(s), known %v, diagnostics %v", years, known, diags)
	}

	unknown := &BudgetModel{StartDate: types.StringValue("2027-01-01"), EndDate: types.StringUnknown()}
	if _, known, diags := validatePeriod(unknown); diags.HasError() || known {
		t.Errorf("unknown end date: known %v, diagnostics %v", known, diags)
	}

	half := &BudgetModel{StartDate: types.StringValue("2027-01-01"), EndDate: types.StringNull()}
	if _, known, diags := validatePeriod(half); diags.HasError() || known {
		t.Errorf("start date only: known %v, diagnostics %v", known, diags)
	}

	// Not in the schema's form: the format validator reports it, not this check.
	malformed := &BudgetModel{StartDate: types.StringValue("1 Jan 2027"), EndDate: types.StringValue("2027-12-31")}
	if _, known, diags := validatePeriod(malformed); diags.HasError() || known {
		t.Errorf("malformed date: known %v, diagnostics %v", known, diags)
	}
}

// TestUnitValidatePeriodReportsEveryProblem pins that an impossible date is
// reported while the other date is still unknown, and that a bad start and a
// bad end are both reported in one pass.
func TestUnitValidatePeriodReportsEveryProblem(t *testing.T) {
	t.Parallel()

	pending := &BudgetModel{StartDate: types.StringUnknown(), EndDate: types.StringValue("2027-02-30")}

	_, known, diags := validatePeriod(pending)
	if known || diags.ErrorsCount() != 1 || !strings.Contains(diags.Errors()[0].Detail(), "not a calendar date") {
		t.Errorf("impossible end with an unknown start: known %v, diagnostics %v", known, diags)
	}

	_, known, diags = validatePeriod(periodConfig("2027-01-15", "2027-12-15"))
	if known || diags.ErrorsCount() != 2 {
		t.Fatalf("mid-month start and end: known %v, diagnostics %v", known, diags)
	}

	if !strings.Contains(diags.Errors()[0].Detail(), "start_date") || !strings.Contains(diags.Errors()[1].Detail(), "end_date") {
		t.Errorf("want a start_date error then an end_date error, got %v", diags)
	}
}

// TestUnitValidateCostsCount pins the amount count against the period's years.
func TestUnitValidateCostsCount(t *testing.T) {
	t.Parallel()

	amounts := func(n int) types.List {
		values := make([]attr.Value, n)
		for i := range values {
			values[i] = types.Float64Value(float64(i + 1))
		}

		return types.ListValueMust(types.Float64Type, values)
	}

	cases := []struct {
		name      string
		interval  string
		years     int64
		costs     types.List
		wantError bool
	}{
		{name: "quarterly over two years", interval: "quarter", years: 2, costs: amounts(8)},
		{name: "monthly over one year", interval: "month", years: 1, costs: amounts(12)},
		{name: "one amount for a one-year yearly budget", interval: "year", years: 1, costs: amounts(1)},
		{name: "one amount per year over three years", interval: "year", years: 3, costs: amounts(3)},
		{name: "interval left to its default of year", interval: "", years: 1, costs: amounts(1)},
		{name: "unset costs", interval: "month", years: 1, costs: types.ListNull(types.Float64Type)},
		{name: "costs not known yet", interval: "month", years: 1, costs: types.ListUnknown(types.Float64Type)},
		{
			name: "an amount not known yet", interval: "month", years: 1,
			costs: types.ListValueMust(types.Float64Type, []attr.Value{types.Float64Unknown()}),
		},
		{name: "too few", interval: "month", years: 1, costs: amounts(5), wantError: true},
		{name: "one year of quarters for two years", interval: "quarter", years: 2, costs: amounts(4), wantError: true},
		// A single amount is applied to the first interval only, and on an
		// update the other intervals keep their old amounts, so it is refused
		// wherever the period has more than one interval.
		{name: "single amount for a monthly budget", interval: "month", years: 1, costs: amounts(1), wantError: true},
		{name: "single amount for a quarterly budget", interval: "quarter", years: 1, costs: amounts(1), wantError: true},
		{name: "single amount for a three-year monthly budget", interval: "month", years: 3, costs: amounts(1), wantError: true},
		{name: "single amount for a two-year yearly budget", interval: "year", years: 2, costs: amounts(1), wantError: true},
		{name: "no amounts at all", interval: "month", years: 1, costs: amounts(0), wantError: true},
		{
			name: "a null amount", interval: "quarter", years: 1, wantError: true,
			costs: types.ListValueMust(types.Float64Type, []attr.Value{
				types.Float64Value(1), types.Float64Null(), types.Float64Value(3), types.Float64Value(4),
			}),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			config := &BudgetModel{Interval: types.StringValue(tc.interval), Costs: tc.costs}
			if diags := validateCostsCount(context.Background(), config, tc.years); diags.HasError() != tc.wantError {
				t.Errorf("got diagnostics %v, want error %v", diags, tc.wantError)
			}
		})
	}
}

// TestUnitValidateCostsCountInterval pins the two cases the table above cannot
// express: an interval that is not known yet defers the check, and a single
// amount is explained, since it reads like a total and is not one.
func TestUnitValidateCostsCountInterval(t *testing.T) {
	t.Parallel()

	one := types.ListValueMust(types.Float64Type, []attr.Value{types.Float64Value(1200.5)})

	pending := &BudgetModel{Interval: types.StringUnknown(), Costs: one}
	if diags := validateCostsCount(context.Background(), pending, 1); diags.HasError() {
		t.Errorf("interval not known yet: %v", diags)
	}

	monthly := &BudgetModel{Interval: types.StringValue("month"), Costs: one}

	diags := validateCostsCount(context.Background(), monthly, 1)
	if !diags.HasError() || !strings.Contains(diags.Errors()[0].Detail(), "first interval only") {
		t.Errorf("single amount for a monthly budget: want the explanation, got %v", diags)
	}
}

// TestUnitValidatePeriodChosen pins that a budget must say which period it
// covers: with neither year nor dates the appliance picks the current year
// for a new budget and keeps an existing budget's period, and neither is the
// null the plan would carry. Unknown values defer the check.
func TestUnitValidatePeriodChosen(t *testing.T) {
	t.Parallel()

	null, unknown := types.StringNull(), types.StringUnknown()

	cases := []struct {
		name       string
		year       types.Int64
		start, end types.String
		wantError  bool
	}{
		{name: "a calendar year", year: types.Int64Value(2027), start: null, end: null},
		{name: "a custom period", year: types.Int64Null(), start: types.StringValue("2027-01-01"), end: types.StringValue("2027-12-31")},
		{
			name: "start date only: the schema reports the missing end",
			year: types.Int64Null(), start: types.StringValue("2027-01-01"), end: null,
		},
		{name: "nothing", year: types.Int64Null(), start: null, end: null, wantError: true},
		{name: "year not known yet", year: types.Int64Unknown(), start: null, end: null},
		{name: "dates not known yet", year: types.Int64Null(), start: unknown, end: unknown},
		{name: "end date not known yet", year: types.Int64Null(), start: null, end: unknown},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			diags := validatePeriodChosen(&BudgetModel{Year: tc.year, StartDate: tc.start, EndDate: tc.end})
			if diags.HasError() != tc.wantError {
				t.Errorf("got diagnostics %v, want error %v", diags, tc.wantError)
			}
		})
	}
}

// TestUnitPeriodIntervals pins the number of intervals a period has, which is
// what the amounts read from the appliance are cut to.
func TestUnitPeriodIntervals(t *testing.T) {
	t.Parallel()

	day := func(v string) *time.Time {
		t.Helper()

		parsed, err := time.Parse(dateLayout, v)
		if err != nil {
			t.Fatal(err)
		}

		return &parsed
	}

	str := func(v string) *string { return &v }

	calendar := func(interval string) sdk.GetBudgets200ResponseAllOfBudget {
		return sdk.GetBudgets200ResponseAllOfBudget{Year: str("2027"), Interval: str(interval)}
	}

	cases := []struct {
		name   string
		budget sdk.GetBudgets200ResponseAllOfBudget
		want   int
		known  bool
	}{
		{name: "calendar year, monthly", budget: calendar("month"), want: 12, known: true},
		{name: "calendar year, quarterly", budget: calendar("quarter"), want: 4, known: true},
		{name: "calendar year, yearly", budget: calendar("year"), want: 1, known: true},
		{name: "no interval given", budget: sdk.GetBudgets200ResponseAllOfBudget{Year: str("2027")}, want: 1, known: true},
		{
			name: "two-year custom period, monthly", want: 24, known: true,
			budget: sdk.GetBudgets200ResponseAllOfBudget{
				Year: str(customYear), Interval: str("month"), StartDate: day("2027-07-01"), EndDate: day("2029-06-30"),
			},
		},
		{
			name: "three-year custom period, quarterly", want: 12, known: true,
			budget: sdk.GetBudgets200ResponseAllOfBudget{
				Year: str(customYear), Interval: str("quarter"), StartDate: day("2027-01-01"), EndDate: day("2029-12-31"),
			},
		},
		{name: "custom period without dates", budget: sdk.GetBudgets200ResponseAllOfBudget{Year: str(customYear), Interval: str("month")}},
		{name: "an interval the provider does not know", budget: calendar("week")},
		{
			name: "a custom period that is not whole years",
			budget: sdk.GetBudgets200ResponseAllOfBudget{
				Year: str(customYear), Interval: str("month"), StartDate: day("2027-01-01"), EndDate: day("2027-11-30"),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, known := periodIntervals(&tc.budget)
			if known != tc.known || got != tc.want {
				t.Errorf("periodIntervals = %d (known %v), want %d (known %v)", got, known, tc.want, tc.known)
			}
		})
	}
}

// TestUnitReadDropsAmountsBeyondThePeriod pins that the amounts read from the
// appliance are cut to the period's intervals. Shortening a monthly custom
// period leaves one amount too many on the appliance, which would otherwise
// read back as 13 amounts against the 12 the configuration has; and a
// custom period's year reads as "custom", with the dates as the configuration.
func TestUnitReadDropsAmountsBeyondThePeriod(t *testing.T) {
	t.Parallel()

	start, _ := time.Parse(dateLayout, "2027-07-01")
	end, _ := time.Parse(dateLayout, "2028-06-30")
	year, interval := customYear, "month"

	amounts := make([]float64, 13)
	for i := range amounts {
		amounts[i] = float64(i + 1)
	}

	var model BudgetModel

	mapGetResponseToModel(&model, &sdk.GetBudgets200ResponseAllOfBudget{
		Year: &year, Interval: &interval, StartDate: &start, EndDate: &end, Costs: amounts,
	})

	if got := len(model.Costs.Elements()); got != 12 {
		t.Errorf("costs has %d amounts, want the 12 the period has intervals for", got)
	}

	if !model.Year.IsNull() || model.StartDate.ValueString() != "2027-07-01" || model.EndDate.ValueString() != "2028-06-30" {
		t.Errorf("custom period: year=%v start=%v end=%v", model.Year, model.StartDate, model.EndDate)
	}

	// Fewer amounts than intervals are left as they are.
	model = BudgetModel{}
	calendar := "2027"

	mapGetResponseToModel(&model, &sdk.GetBudgets200ResponseAllOfBudget{Year: &calendar, Interval: &interval, Costs: amounts[:3]})

	if got := len(model.Costs.Elements()); got != 3 || model.Year.ValueInt64() != 2027 {
		t.Errorf("calendar year with three amounts: %d amounts, year %v", got, model.Year)
	}
}
