// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package budget_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers/capabilities"
	"github.com/HPE/terraform-provider-hpe/provider/adapter"
)

// forecastID is the appliance's built-in forecast model, Least Squares Method.
const forecastID = "1"

// adoptedBudget creates a budget with a forecast model, forgets it (a removed
// block, so it stays on the appliance) and returns the import block that
// adopts it again, with the configuration builder the steps share.
func adoptedBudget(t *testing.T) (config func(extra string) string, adopt string) {
	t.Helper()

	name := acctest.RandomWithPrefix(t.Name())
	const rn = "hpe_morpheus_budget.test"

	config = func(extra string) string {
		return fmt.Sprintf(`
resource "hpe_morpheus_budget" "test" {
  name     = %q
  year     = 2027
  interval = "year"
%s
}
`, name, extra)
	}

	const forget = `
removed {
  from = hpe_morpheus_budget.test

  lifecycle {
    destroy = false
  }
}
`

	// The import block takes the budget's id from a variable, set once the
	// budget exists: the configuration is written before the id is known.
	idVar := "TF_VAR_budget_id_" + strconv.FormatInt(int64(acctest.RandInt()), 10)
	adopt = fmt.Sprintf(`
variable %q {
  type = string
}

import {
  to = hpe_morpheus_budget.test
  id = var.%s
}
`, idVar[len("TF_VAR_"):], idVar[len("TF_VAR_"):])

	t.Cleanup(func() {
		id, ok := os.LookupEnv(idVar)
		_ = os.Unsetenv(idVar)

		budgetID, err := strconv.ParseInt(id, 10, 64)
		if !ok || err != nil {
			return
		}

		client, err := testhelpers.NewClientForServer(context.Background(), "")
		if err != nil {
			t.Logf("cleanup: no client to remove budget %d: %v", budgetID, err)

			return
		}

		// Already removed when the test ran to its destroy; this covers a
		// failure while the budget is outside Terraform's state.
		_, _, _ = client.BudgetsAPI.RemoveBudgets(context.Background(), budgetID).Execute()
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: testhelpers.ProviderBlock() + config("  forecast_type_id = "+forecastID),
				Check: resource.ComposeTestCheckFunc(
					func(s *terraform.State) error {
						rs := s.RootModule().Resources[rn]
						if rs == nil {
							return errors.New("budget not found in state")
						}

						return os.Setenv(idVar, rs.Primary.ID)
					},
					resource.TestCheckResourceAttr(rn, "forecast_type_id", forecastID),
				),
			},
			{
				Config: testhelpers.ProviderBlock() + forget,
			},
		},
	})

	if _, ok := os.LookupEnv(idVar); !ok {
		t.Fatal("the budget was not created, so there is nothing to import")
	}

	return config, adopt
}

// TestAccMorpheusBudgetResourceExistingForecastIsKept pins that a budget which
// already has a forecast model keeps it when the configuration never mentions
// one: imported under a configuration without forecast_type_id, the import
// changes nothing and the plan afterwards is empty.
func TestAccMorpheusBudgetResourceExistingForecastIsKept(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}

	const rn = "hpe_morpheus_budget.test"

	config, adopt := adoptedBudget(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: testhelpers.ProviderBlock() + config("") + adopt,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectKnownValue(rn, tfjsonpath.New("forecast_type_id"), knownvalue.Int64Exact(1)),
						plancheck.ExpectResourceAction(rn, plancheck.ResourceActionNoop),
					},
				},
				Check: resource.TestCheckResourceAttr(rn, "forecast_type_id", forecastID),
			},
			{
				Config: testhelpers.ProviderBlock() + config("") + adopt,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.TestCheckResourceAttr(rn, "forecast_type_id", forecastID),
			},
		},
	})
}

// TestAccMorpheusBudgetResourceForecastRemovedAfterAdoption pins that a
// forecast model can be removed from a budget that was adopted without a
// change. Imported under a configuration that sets the model it already has,
// nothing changes on the appliance, but one update is planned to record what
// the configuration sets; removing the model afterwards clears it.
func TestAccMorpheusBudgetResourceForecastRemovedAfterAdoption(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}

	const rn = "hpe_morpheus_budget.test"

	config, adopt := adoptedBudget(t)
	withForecast := testhelpers.ProviderBlock() + config("  forecast_type_id = "+forecastID) + adopt

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: withForecast,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(rn, plancheck.ResourceActionUpdate),
						plancheck.ExpectKnownValue(rn, tfjsonpath.New("forecast_type_id"), knownvalue.Int64Exact(1)),
					},
				},
				Check: resource.TestCheckResourceAttr(rn, "forecast_type_id", forecastID),
			},
			{
				// That update was the only one: the plan is quiet afterwards.
				Config: withForecast,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: testhelpers.ProviderBlock() + config("") + adopt,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(rn, plancheck.ResourceActionUpdate),
						plancheck.ExpectKnownValue(rn, tfjsonpath.New("forecast_type_id"), knownvalue.Null()),
					},
				},
				Check: resource.TestCheckNoResourceAttr(rn, "forecast_type_id"),
			},
			{
				Config: testhelpers.ProviderBlock() + config("") + adopt,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// TestAccMorpheusBudgetResourceChangedOnAdoption pins the other import: a
// configuration that differs from the budget as imported. The first update
// is then an ordinary one that applies the difference (here a description
// the budget did not have), and it records what the configuration sets just
// the same, so the forecast model can still be removed afterwards.
func TestAccMorpheusBudgetResourceChangedOnAdoption(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}

	const (
		rn          = "hpe_morpheus_budget.test"
		description = "  description = \"set on import\"\n"
	)

	config, adopt := adoptedBudget(t)
	differing := testhelpers.ProviderBlock() + config(description+"  forecast_type_id = "+forecastID) + adopt

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: differing,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(rn, plancheck.ResourceActionUpdate),
						plancheck.ExpectKnownValue(rn, tfjsonpath.New("description"), knownvalue.StringExact("set on import")),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(rn, "description", "set on import"),
					resource.TestCheckResourceAttr(rn, "forecast_type_id", forecastID),
				),
			},
			{
				Config: differing,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: testhelpers.ProviderBlock() + config(description) + adopt,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(rn, plancheck.ResourceActionUpdate),
						plancheck.ExpectKnownValue(rn, tfjsonpath.New("forecast_type_id"), knownvalue.Null()),
					},
				},
				Check: resource.TestCheckNoResourceAttr(rn, "forecast_type_id"),
			},
		},
	})
}
