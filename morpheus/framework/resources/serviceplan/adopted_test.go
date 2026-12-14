// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package serviceplan_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/role"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/tenant"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers/capabilities"
)

const adoptedRN = "hpe_morpheus_service_plan.test"

// adoptedPlan is a private service plan with a region and a tenant that has
// been created, then forgotten (a removed block, so it stays on the
// appliance), ready to be imported again.
type adoptedPlan struct {
	// deps is the provider block and the tenant and role the plan refers to.
	deps string
	// config renders the plan with the region given and extra lines.
	config func(region, extra string) string
	// adopt is the import block that brings the plan back under management.
	adopt string
}

// tenants is the configuration line that scopes the plan to the tenant.
const tenants = "  tenant_ids  = [hpe_morpheus_tenant.example.id]"

// newAdoptedPlan creates the plan with region eu-north-1 and the tenant and
// forgets it. The configuration sets every optional limit and the sort
// order, so nothing the tests rely on can depend on one of those being left
// for the appliance to fill in.
func newAdoptedPlan(t *testing.T) adoptedPlan {
	t.Helper()

	name := acctest.RandomWithPrefix(t.Name())

	roleConfig, err := role.RenderRoleTenantConfig(t, map[string]string{"Name": name})
	if err != nil {
		t.Fatal(err)
	}

	// The subdomain is limited to 63 characters.
	tenantConfig, err := tenant.RenderTenantConfig(t, map[string]string{
		"Name":       name,
		"Subdomain":  acctest.RandomWithPrefix("tf-plan"),
		"BaseRoleId": "hpe_morpheus_role.example.id",
	})
	if err != nil {
		t.Fatal(err)
	}

	p := adoptedPlan{deps: testhelpers.ProviderBlock() + roleConfig + tenantConfig}

	p.config = func(region, extra string) string {
		if region != "" {
			extra = fmt.Sprintf("  region_code = %q\n", region) + extra
		}

		return fmt.Sprintf(`
resource "hpe_morpheus_service_plan" "test" {
  name                = %q
  code                = %q
  provision_type_code = "arm"
  max_memory          = 4294967296
  max_storage         = 536870912
  cores_per_socket    = 1
  visibility          = "private"
  sort_order          = 100
  max_cores           = 4
  max_cpu             = 2
  max_gpus            = 1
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

	// The import block takes the plan's id from a variable, set once the plan
	// exists: the configuration is written before the id is known.
	variable := "plan_id_" + strconv.Itoa(acctest.RandInt())
	idVar := "TF_VAR_" + variable

	p.adopt = fmt.Sprintf(`
variable %q {
  type = string
}

import {
  to = hpe_morpheus_service_plan.test
  id = var.%s
}
`, variable, variable)

	t.Cleanup(func() {
		id, ok := os.LookupEnv(idVar)
		_ = os.Unsetenv(idVar)

		planID, err := strconv.ParseInt(id, 10, 64)
		if !ok || err != nil {
			return
		}

		client, err := testhelpers.NewClientForServer(context.Background(), "")
		if err != nil {
			t.Logf("cleanup: no client to remove service plan %d: %v", planID, err)

			return
		}

		// Already removed when the test ran to its destroy; this covers a
		// failure while the plan is outside Terraform's state.
		_, _, _ = client.ServicePlansAPI.RemoveServicePlans(context.Background(), planID).Execute()
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: p.deps + p.config("eu-north-1", tenants),
				Check: resource.ComposeTestCheckFunc(
					func(s *terraform.State) error {
						rs := s.RootModule().Resources[adoptedRN]
						if rs == nil {
							return errors.New("service plan not found in state")
						}

						return os.Setenv(idVar, rs.Primary.ID)
					},
					resource.TestCheckResourceAttr(adoptedRN, "region_code", "eu-north-1"),
					resource.TestCheckResourceAttr(adoptedRN, "tenant_ids.#", "1"),
				),
			},
			{
				// Forget the plan; the tenant and its role stay managed.
				Config: p.deps + forget,
			},
		},
	})

	if _, ok := os.LookupEnv(idVar); !ok {
		t.Fatal("the service plan was not created, so there is nothing to import")
	}

	return p
}

// removedAndCleared is the step that removes the region and the tenant from
// the configuration and checks both are cleared: a tenant left behind keeps
// access to the plan.
func removedAndCleared(p adoptedPlan) resource.TestStep {
	return resource.TestStep{
		Config: p.deps + p.config("", "") + p.adopt,
		ConfigPlanChecks: resource.ConfigPlanChecks{
			PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction(adoptedRN, plancheck.ResourceActionUpdate),
				plancheck.ExpectKnownValue(adoptedRN, tfjsonpath.New("region_code"), knownvalue.Null()),
				plancheck.ExpectKnownValue(adoptedRN, tfjsonpath.New("tenant_ids"), knownvalue.Null()),
			},
		},
		Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckNoResourceAttr(adoptedRN, "region_code"),
			resource.TestCheckNoResourceAttr(adoptedRN, "tenant_ids.#"),
		),
	}
}

// TestAccMorpheusServicePlanResourceRemovedAfterAdoption pins that a region
// and a tenant can be removed from a plan that was adopted without a change.
// The plan is imported under a configuration that sets the values it already
// has. None of its settings change, but one update is planned to record what
// the configuration sets; removing both afterwards clears them.
func TestAccMorpheusServicePlanResourceRemovedAfterAdoption(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}

	p := newAdoptedPlan(t)
	matching := p.deps + p.config("eu-north-1", tenants) + p.adopt

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// Only last_updated is to change: the update re-sends the
				// values the plan already has.
				Config: matching,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(adoptedRN, plancheck.ResourceActionUpdate),
						plancheck.ExpectKnownValue(adoptedRN, tfjsonpath.New("region_code"), knownvalue.StringExact("eu-north-1")),
						plancheck.ExpectUnknownValue(adoptedRN, tfjsonpath.New("last_updated")),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(adoptedRN, "region_code", "eu-north-1"),
					resource.TestCheckResourceAttr(adoptedRN, "tenant_ids.#", "1"),
				),
			},
			{
				// That update was the only one: the plan is quiet afterwards.
				Config: matching,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			removedAndCleared(p),
		},
	})
}

// TestAccMorpheusServicePlanResourceChangedOnAdoption pins the other import:
// a configuration that differs from the plan as imported. The first update
// is then an ordinary one that applies the difference (here a new region),
// and it records what the configuration sets just the same, so the region
// and the tenant can still be removed afterwards.
func TestAccMorpheusServicePlanResourceChangedOnAdoption(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}

	p := newAdoptedPlan(t)
	differing := p.deps + p.config("eu-west-1", tenants) + p.adopt

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: differing,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(adoptedRN, plancheck.ResourceActionUpdate),
						plancheck.ExpectKnownValue(adoptedRN, tfjsonpath.New("region_code"), knownvalue.StringExact("eu-west-1")),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(adoptedRN, "region_code", "eu-west-1"),
					resource.TestCheckResourceAttr(adoptedRN, "tenant_ids.#", "1"),
				),
			},
			{
				Config: differing,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			removedAndCleared(p),
		},
	})
}
