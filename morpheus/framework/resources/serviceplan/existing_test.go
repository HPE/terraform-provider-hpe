// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package serviceplan_test

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers/capabilities"
)

// TestAccMorpheusServicePlanResourceExistingSettingsAreKept pins that a plan
// which already has a region code and customizable data volumes keeps them
// when the configuration never mentions either. The plan is created with
// both, forgotten (a removed block, so it stays on the appliance), and
// imported under a configuration that omits both: the import must change
// neither, and the plan afterwards must be empty.
func TestAccMorpheusServicePlanResourceExistingSettingsAreKept(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}

	name := acctest.RandomWithPrefix(t.Name())
	const rn = "hpe_morpheus_service_plan.test"

	config := func(extra string) string {
		return fmt.Sprintf(`
resource "hpe_morpheus_service_plan" "test" {
  name                = %q
  code                = %q
  provision_type_code = "arm"
  max_memory          = 4294967296
  max_storage         = 536870912
  cores_per_socket    = 1
%s
}
`, name, strings.ToLower(name), extra)
	}

	const forget = `
removed {
  from = hpe_morpheus_service_plan.test

  lifecycle {
    destroy = false
  }
}
`

	kept := resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckResourceAttr(rn, "region_code", "eu-north-1"),
		resource.TestCheckResourceAttr(rn, "custom_max_data_storage", "true"),
	)

	var id string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testhelpers.ProviderBlock() +
					config("  region_code             = \"eu-north-1\"\n  custom_max_data_storage = true"),
				Check: resource.ComposeTestCheckFunc(
					func(s *terraform.State) error {
						rs := s.RootModule().Resources[rn]
						if rs == nil {
							return errors.New("service plan not found in state")
						}

						id = rs.Primary.ID

						return nil
					},
					kept,
				),
			},
			{
				Config: testhelpers.ProviderBlock() + forget,
			},
		},
	})

	if id == "" {
		t.Fatal("the service plan was not created, so there is nothing to import")
	}

	// The plan is outside Terraform's state between the two cases, so a
	// failure in the second would leave it on the appliance.
	t.Cleanup(func() {
		planID, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			return
		}

		client, err := testhelpers.NewClientForServer(context.Background(), "")
		if err != nil {
			t.Logf("cleanup: no client to remove service plan %d: %v", planID, err)

			return
		}

		// Already removed when the second case ran to its destroy.
		_, _, _ = client.ServicePlansAPI.RemoveServicePlans(context.Background(), planID).Execute()
	})

	imported := testhelpers.ProviderBlock() + config("") + `
import {
  to = hpe_morpheus_service_plan.test
  id = ` + id + `
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: imported,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectKnownValue(rn, tfjsonpath.New("region_code"), knownvalue.StringExact("eu-north-1")),
						plancheck.ExpectKnownValue(rn, tfjsonpath.New("custom_max_data_storage"), knownvalue.Bool(true)),
						plancheck.ExpectResourceAction(rn, plancheck.ResourceActionNoop),
					},
				},
				Check: kept,
			},
			{
				Config: testhelpers.ProviderBlock() + config(""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: kept,
			},
		},
	})
}
