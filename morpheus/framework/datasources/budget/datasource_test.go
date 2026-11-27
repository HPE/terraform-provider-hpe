// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package budget_test

import (
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers/capabilities"
	"github.com/HPE/terraform-provider-hpe/provider/adapter"
)

func TestMain(m *testing.M) {
	code := testhelpers.TestMain(m)
	testhelpers.WriteMergedResults()
	os.Exit(code)
}

// TestAccMorpheusBudgetDataSourceOk creates a monthly budget with amounts and
// reads it back by name and by id: the period, amounts, totals, currency and
// the appliance's per-interval view all come through the data source.
func TestAccMorpheusBudgetDataSourceOk(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}

	t.Parallel()

	name := acctest.RandomWithPrefix(t.Name())

	config := testhelpers.ProviderBlock() + `
resource "hpe_morpheus_budget" "example" {
  name     = "` + name + `"
  year     = 2027
  interval = "month"
  costs    = [100.5, 100, 110, 120, 100, 100, 100, 100, 100, 100, 100, 2000.25]
}

data "hpe_morpheus_budget" "by_name" {
  name = hpe_morpheus_budget.example.name
}

data "hpe_morpheus_budget" "by_id" {
  id = hpe_morpheus_budget.example.id
}
`

	byName := "data.hpe_morpheus_budget.by_name"
	byID := "data.hpe_morpheus_budget.by_id"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(byName, "id", "hpe_morpheus_budget.example", "id"),
					resource.TestCheckResourceAttr(byName, "year", "2027"),
					resource.TestCheckResourceAttr(byName, "interval", "month"),
					resource.TestCheckResourceAttr(byName, "scope", "account"),
					resource.TestCheckResourceAttr(byName, "start_date", "2027-01-01"),
					resource.TestCheckResourceAttr(byName, "end_date", "2027-12-31"),
					resource.TestCheckResourceAttr(byName, "costs.#", "12"),
					resource.TestCheckResourceAttr(byName, "costs.0", "100.5"),
					resource.TestCheckResourceAttr(byName, "total_cost", "3130.75"),
					resource.TestCheckResourceAttrSet(byName, "currency"),
					resource.TestCheckResourceAttr(byName, "intervals.#", "12"),
					resource.TestCheckResourceAttr(byName, "intervals.0.index", "1"),
					resource.TestCheckResourceAttr(byName, "intervals.0.budget", "100.5"),
					resource.TestCheckResourceAttr(byName, "intervals.0.start_date", "2027-01-01"),
					resource.TestCheckResourceAttr(byName, "intervals.0.end_date", "2027-01-31"),
					resource.TestCheckResourceAttrSet(byName, "intervals.0.cost"),
					resource.TestCheckNoResourceAttr(byName, "forecast_type_id"),
					resource.TestCheckResourceAttr(byID, "name", name),
					resource.TestCheckResourceAttr(byID, "costs.11", "2000.25"),
				),
			},
		},
	})
}
