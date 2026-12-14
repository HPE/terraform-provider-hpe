package budget_test

import (
	"os"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/budget"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers/capabilities"
	"github.com/HPE/terraform-provider-hpe/provider/adapter"
)

func TestMain(m *testing.M) {
	code := testhelpers.TestMain(m)
	testhelpers.WriteMergedResults()
	os.Exit(code)
}

func TestAccMorpheusBudgetResourceExampleOk(t *testing.T) {
	defer testhelpers.RecordResult(t)

	capabilities.MustHaveOrSkip(t, capabilities.All)

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}
	t.Parallel()

	providerConfig := testhelpers.ProviderBlock()
	name := acctest.RandomWithPrefix(t.Name())

	resourceConfig, err := budget.RenderBudgetConfig(t, map[string]string{
		"Name": name,
	})
	if err != nil {
		t.Fatal(err)
	}

	resourceName := "hpe_morpheus_budget.example"
	checks := resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckResourceAttr(resourceName, "name", name),
		resource.TestCheckResourceAttr(resourceName, "description", "First quarter cloud spending budget"),
		resource.TestCheckResourceAttr(resourceName, "year", "2025"),
		resource.TestCheckResourceAttr(resourceName, "interval", "year"),
		resource.TestCheckResourceAttr(resourceName, "scope", "account"),
		resource.TestCheckResourceAttr(resourceName, "enabled", "true"),
	)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: providerConfig + resourceConfig,
				Check:  checks,
			},
			{
				Config:             providerConfig + resourceConfig,
				ExpectNonEmptyPlan: false,
				PlanOnly:           true,
			},
			{
				ImportState:       true,
				ImportStateVerify: true,
				ResourceName:      "hpe_morpheus_budget.example",
			},
		},
	})
}

func TestAccMorpheusBudgetResourceUpdateOk(t *testing.T) {
	defer testhelpers.RecordResult(t)

	capabilities.MustHaveOrSkip(t, capabilities.All)

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}
	t.Parallel()

	providerConfig := testhelpers.ProviderBlock()
	name := acctest.RandomWithPrefix(t.Name())

	createConfig, err := budget.RenderBudgetConfig(t, map[string]string{
		"Name": name,
	})
	if err != nil {
		t.Fatal(err)
	}

	updateConfig := `
resource "hpe_morpheus_budget" "example" {
  name        = "` + name + `"
  description = "Updated budget description"
  year        = 2025
  interval    = "year"
  scope       = "account"
  enabled     = false
}
`

	resourceName := "hpe_morpheus_budget.example"
	createChecks := resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckResourceAttr(resourceName, "name", name),
		resource.TestCheckResourceAttr(resourceName, "description", "First quarter cloud spending budget"),
		resource.TestCheckResourceAttr(resourceName, "year", "2025"),
		resource.TestCheckResourceAttr(resourceName, "interval", "year"),
		resource.TestCheckResourceAttr(resourceName, "scope", "account"),
		resource.TestCheckResourceAttr(resourceName, "enabled", "true"),
	)
	updateChecks := resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckResourceAttr(resourceName, "name", name),
		resource.TestCheckResourceAttr(resourceName, "description", "Updated budget description"),
		resource.TestCheckResourceAttr(resourceName, "year", "2025"),
		resource.TestCheckResourceAttr(resourceName, "interval", "year"),
		resource.TestCheckResourceAttr(resourceName, "scope", "account"),
		resource.TestCheckResourceAttr(resourceName, "enabled", "false"),
	)
	checkInPlaceUpdate := resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{
			plancheck.ExpectResourceAction(resourceName, plancheck.ResourceActionUpdate),
		},
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: providerConfig + createConfig,
				Check:  createChecks,
			},
			{
				Config:           providerConfig + updateConfig,
				Check:            updateChecks,
				ConfigPlanChecks: checkInPlaceUpdate,
			},
			{
				Config:             providerConfig + updateConfig,
				ExpectNonEmptyPlan: false,
				PlanOnly:           true,
			},
		},
	})
}

// TestAccMorpheusBudgetResourceAmountsOk creates a yearly budget with twelve
// monthly amounts and a forecast model, changes the amounts and drops the
// forecast in place, and imports it. The amounts are decimals in the account's
// currency; the totals are computed by the appliance.
func TestAccMorpheusBudgetResourceAmountsOk(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}

	t.Parallel()

	name := acctest.RandomWithPrefix(t.Name())
	resourceName := "hpe_morpheus_budget.amounts"

	render := func(costs, forecast string) string {
		return testhelpers.ProviderBlock() + `
resource "hpe_morpheus_budget" "amounts" {
  name     = "` + name + `"
  year     = 2027
  interval = "month"
  costs    = [` + costs + `]
` + forecast + `
}
`
	}

	twelve := "100.5, 100, 110, 120, 100, 100, 100, 100, 100, 100, 100, 2000.25"
	twelveChanged := "200, 200, 200, 200, 200, 200, 200, 200, 200, 200, 200, 200"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: render(twelve, `  forecast_type_id = 1`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "costs.#", "12"),
					resource.TestCheckResourceAttr(resourceName, "costs.0", "100.5"),
					resource.TestCheckResourceAttr(resourceName, "costs.11", "2000.25"),
					resource.TestCheckResourceAttr(resourceName, "total_cost", "3130.75"),
					resource.TestCheckResourceAttr(resourceName, "forecast_type_id", "1"),
					resource.TestCheckResourceAttrSet(resourceName, "currency"),
					resource.TestCheckResourceAttrSet(resourceName, "average_cost"),
					resource.TestCheckNoResourceAttr(resourceName, "start_date"),
				),
			},
			{
				Config:   render(twelve, `  forecast_type_id = 1`),
				PlanOnly: true,
			},
			{
				// New amounts, forecast removed (cleared on the appliance).
				Config: render(twelveChanged, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(resourceName, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "costs.0", "200"),
					resource.TestCheckResourceAttr(resourceName, "total_cost", "2400"),
					resource.TestCheckNoResourceAttr(resourceName, "forecast_type_id"),
				),
			},
			{
				ImportState:       true,
				ImportStateVerify: true,
				ResourceName:      resourceName,
			},
		},
	})
}

// TestAccMorpheusBudgetResourceCustomPeriodOk creates a budget over an explicit
// two-year period with quarterly amounts (eight of them), checks the dates
// read back as configured although the appliance stores the end as the end
// of its month, and imports it.
func TestAccMorpheusBudgetResourceCustomPeriodOk(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}

	t.Parallel()

	name := acctest.RandomWithPrefix(t.Name())
	resourceName := "hpe_morpheus_budget.custom"

	config := testhelpers.ProviderBlock() + `
resource "hpe_morpheus_budget" "custom" {
  name       = "` + name + `"
  start_date = "2027-07-01"
  end_date   = "2029-06-30"
  interval   = "quarter"
  costs      = [1, 2, 3, 4, 5, 6, 7, 8]
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "start_date", "2027-07-01"),
					resource.TestCheckResourceAttr(resourceName, "end_date", "2029-06-30"),
					resource.TestCheckNoResourceAttr(resourceName, "year"),
					resource.TestCheckResourceAttr(resourceName, "costs.#", "8"),
					resource.TestCheckResourceAttr(resourceName, "total_cost", "36"),
				),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
			{
				ImportState:       true,
				ImportStateVerify: true,
				ResourceName:      resourceName,
			},
		},
	})
}

// TestAccMorpheusBudgetResourceAmountCountRejected pins the plan-time check:
// a monthly budget with five amounts is refused before anything is created.
func TestAccMorpheusBudgetResourceAmountCountRejected(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	t.Parallel()

	config := testhelpers.ProviderBlock() + `
resource "hpe_morpheus_budget" "bad" {
  name     = "` + acctest.RandomWithPrefix(t.Name()) + `"
  year     = 2027
  interval = "month"
  costs    = [1, 2, 3, 4, 5]
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config:      config,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`costs has 5 amount\(s\); the period has 12 interval`),
			},
		},
	})
}

// TestAccMorpheusBudgetResourcePeriodRejected pins the plan-time checks on a
// custom period, with no amounts set: a start that is not the first of a
// month, an end that is not the last of one, and a date that is not on the
// calendar are each refused before anything is created.
func TestAccMorpheusBudgetResourcePeriodRejected(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	t.Parallel()

	name := acctest.RandomWithPrefix(t.Name())

	config := func(start, end string) string {
		return testhelpers.ProviderBlock() + `
resource "hpe_morpheus_budget" "bad" {
  name       = "` + name + `"
  start_date = "` + start + `"
  end_date   = "` + end + `"
}
`
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config:      config("2027-01-15", "2027-12-31"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`start_date 2027-01-15 is not the first day of its month`),
			},
			{
				Config:      config("2027-01-01", "2027-12-15"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`end_date 2027-12-15 is not the last day of its month`),
			},
			{
				Config:      config("2027-03-01", "2028-02-30"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`end_date "2028-02-30" is not a calendar date`),
			},
		},
	})
}

// TestAccMorpheusBudgetResourceSingleAmountRejected pins that a single amount
// is refused for a budget with monthly or quarterly intervals, before anything
// is created. It is not spread over the intervals: the appliance applies it to
// the first one only, and on an update it leaves the other intervals as they
// were, so a list cut down to one amount would read back with the old amounts
// still in it. A yearly budget, which has one interval, still takes one.
func TestAccMorpheusBudgetResourceSingleAmountRejected(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	t.Parallel()

	name := acctest.RandomWithPrefix(t.Name())

	config := func(interval string) string {
		return testhelpers.ProviderBlock() + `
resource "hpe_morpheus_budget" "single" {
  name     = "` + name + `"
  year     = 2027
  interval = "` + interval + `"
  costs    = [1200.5]
}
`
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config:      config("month"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`costs has 1 amount\(s\); the period has 12 interval`),
			},
			{
				Config:      config("quarter"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`costs has 1 amount\(s\); the period has 4 interval`),
			},
			{
				// One interval, one amount: accepted (planned, not applied).
				Config:             config("year"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// TestAccMorpheusBudgetResourcePeriodRequired pins that a budget with neither
// year nor start_date and end_date is refused at plan time: the appliance
// would give it the current year, which is not the null the plan carries.
func TestAccMorpheusBudgetResourcePeriodRequired(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	t.Parallel()

	config := testhelpers.ProviderBlock() + `
resource "hpe_morpheus_budget" "none" {
  name = "` + acctest.RandomWithPrefix(t.Name()) + `"
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config:      config,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Missing budget period`),
			},
		},
	})
}

// TestAccMorpheusBudgetResourceYearWithDatesRejected pins what a configuration
// written for an earlier release meets: year together with start_date and
// end_date was accepted then (the dates were ignored) and is refused now,
// because the dates are a custom period that replaces the year.
func TestAccMorpheusBudgetResourceYearWithDatesRejected(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	t.Parallel()

	config := testhelpers.ProviderBlock() + `
resource "hpe_morpheus_budget" "both" {
  name       = "` + acctest.RandomWithPrefix(t.Name()) + `"
  year       = 2027
  start_date = "2027-01-01"
  end_date   = "2027-12-31"
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config:      config,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`(?s)Invalid Attribute Combination.*cannot be specified when`),
			},
		},
	})
}
