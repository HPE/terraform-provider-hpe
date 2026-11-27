// (C) Copyright 2025 Hewlett Packard Enterprise Development LP

package serviceplan_test

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/group"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/role"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/tenant"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers/capabilities"
	"github.com/HPE/terraform-provider-hpe/provider"
	"github.com/HPE/terraform-provider-hpe/provider/adapter"
)

func TestMain(m *testing.M) {
	code := testhelpers.TestMain(m)
	testhelpers.WriteMergedResults()
	os.Exit(code)
}

func newProviderWithError() (tfprotov6.ProviderServer, error) {
	providerInstance := provider.New("test", adapter.NewMorpheus())()

	return providerserver.NewProtocol6WithError(providerInstance)()
}

var testAccProtoV6ProviderFactories = map[string]func() (
	tfprotov6.ProviderServer, error,
){
	"hpe": newProviderWithError,
}

func TestAccMorpheusServicePlanResourceRequiredAttrsOk(t *testing.T) {
	t.Parallel()
	defer testhelpers.RecordResult(t)

	capabilities.MustHaveOrSkip(t, capabilities.All)

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}

	providerConfig := testhelpers.ProviderBlock()

	name := acctest.RandomWithPrefix(t.Name())

	code := strings.ToLower(name)

	resourceConfig := `
resource "hpe_morpheus_service_plan" "example_required" {
  name                   = "` + name + `"
  code                   = "` + code + `"
  max_memory             = 4294967296
  sort_order             = 10000
  max_storage            = 0
  cores_per_socket       = 1
	provision_type_code    = "arm"
}
	`
	checks := []resource.TestCheckFunc{
		// Top-level attributes
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_required",
			"name",
			name,
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_required",
			"code",
			code,
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_required",
			"max_memory",
			"4294967296",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_required",
			"max_storage",
			"0",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_required",
			"provision_type_code",
			"arm",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_required",
			"sort_order",
			"10000",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_required",
			"cores_per_socket",
			"1",
		),
		// max_disks is left out of the configuration, so the create request
		// must not carry it: Morpheus then keeps maxDisks null (no disk-count
		// limit), which reads back as an unset attribute. Before MORPH-18341
		// the unknown planned value was sent as 0 and read back as "0", and
		// every instance on the plan failed with "Number of volumes must be
		// between 1 and 0 for the selected plan".
		resource.TestCheckNoResourceAttr(
			"hpe_morpheus_service_plan.example_required",
			"max_disks",
		),
	}

	checkFn := resource.ComposeAggregateTestCheckFunc(checks...)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             providerConfig + resourceConfig,
				ExpectNonEmptyPlan: false,
				Check:              checkFn,
				PlanOnly:           false,
			},
			{
				Config:             providerConfig + resourceConfig,
				PlanOnly:           true,
				ExpectNonEmptyPlan: false, // Ensures the plan is empty, validating no drift
			},
			{
				ImportState:       true,
				ImportStateVerify: true, // Check state post import
				ResourceName:      "hpe_morpheus_service_plan.example_required",
				Check:             checkFn,
			},
		},
	})
}

func TestAccMorpheusServicePlanResourceAllAttrsOk(t *testing.T) {
	t.Parallel()
	defer testhelpers.RecordResult(t)

	capabilities.MustHaveOrSkip(t, capabilities.All)

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}

	providerConfig := testhelpers.ProviderBlock()

	name := acctest.RandomWithPrefix(t.Name())
	code := strings.ToLower(name)

	resourceConfig := `
resource "hpe_morpheus_service_plan" "example_all" {
  name                   = "` + name + `"
  code                   = "` + code + `"
  max_memory             = 4294967296
  max_storage            = 0
  add_volumes            = true
  cores_per_socket       = 1
  custom_cores           = true
  custom_cpu             = false
  custom_max_memory      = true
  custom_max_storage     = true
  description            = "test serviceplan"
  max_cores              = 1
  max_cpu                = 0
  max_disks              = 2
  memory_size_type       = "mb"
  price_set_ids           = [1]
  provision_type_code    = "arm"
  sort_order             = 10000
  storage_size_type      = "gb"

  config_ranges =  {
    min_storage           = 1
    max_storage           = 2
    min_memory            = 1048576
    max_memory            = 2097152
    min_cores             = 1
    max_cores             = 2
    min_sockets           = 1
    max_sockets           = 10
    min_cores_per_socket  = 1
    max_cores_per_socket  = 10
  }
}
	`
	checks := []resource.TestCheckFunc{
		// Top-level attributes
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"name",
			name,
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"code",
			code,
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"max_memory",
			"4294967296",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"max_storage",
			"0",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"add_volumes",
			"true",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"cores_per_socket",
			"1",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"custom_cores",
			"true",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"custom_cpu",
			"false",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"custom_max_memory",
			"true",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"custom_max_storage",
			"true",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"description",
			"test serviceplan",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"max_cores",
			"1",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"max_cpu",
			"0",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"max_disks",
			"2",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"memory_size_type",
			"mb",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"provision_type_code",
			"arm",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"sort_order",
			"10000",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"storage_size_type",
			"gb",
		),

		// Set (price_set_ids)
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"price_set_ids.#",
			"1",
		),
		resource.TestCheckTypeSetElemAttr(
			"hpe_morpheus_service_plan.example_all",
			"price_set_ids.*",
			"1",
		),

		// Nested block (config_ranges)
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"config_ranges.min_storage",
			"1",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"config_ranges.max_storage",
			"2",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"config_ranges.min_memory",
			"1048576",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"config_ranges.max_memory",
			"2097152",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"config_ranges.min_cores",
			"1",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"config_ranges.max_cores",
			"2",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"config_ranges.min_sockets",
			"1",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"config_ranges.max_sockets",
			"10",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"config_ranges.min_cores_per_socket",
			"1",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_all",
			"config_ranges.max_cores_per_socket",
			"10",
		),
	}
	checkFn := resource.ComposeAggregateTestCheckFunc(checks...)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             providerConfig + resourceConfig,
				ExpectNonEmptyPlan: false,
				Check:              checkFn,
				PlanOnly:           false,
			},
			{
				Config:             providerConfig + resourceConfig,
				PlanOnly:           true,
				ExpectNonEmptyPlan: false, // Ensures the plan is empty, validating no drift
			},
			{
				ImportState:       true,
				ImportStateVerify: true, // Check state post import
				ResourceName:      "hpe_morpheus_service_plan.example_all",
				Check:             checkFn,
			},
		},
	})
}

// Tests that our example file template used for docs is a valid config
func TestAccMorpheusServicePlanResourceExampleOk(t *testing.T) {
	t.Parallel()
	defer testhelpers.RecordResult(t)

	capabilities.MustHaveOrSkip(t, capabilities.All)

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}

	providerConfig := testhelpers.ProviderBlock()

	name := acctest.RandomWithPrefix(t.Name())
	code := strings.ToLower(name)

	resourceConfig, err := testhelpers.RenderExample(t, "example.tf.tmpl",
		"Name", name,
		"Code", code,
		"SortOrder", "10000",
		"MaxMemory", "4294967296",
		"MaxStorage", "536870912",
		"ProvisionTypeCode", "arm",
		"CustomMaxStorage", "true",
		"CoresPerSocket", "1",
		"ConfigRangesMinStorage", "268435456",
		"ConfigRangesMaxStorage", "536870912")
	if err != nil {
		t.Fatal(err)
	}

	checks := []resource.TestCheckFunc{
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_service_plan",
			"name",
			name,
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_service_plan",
			"code",
			code,
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_service_plan",
			"max_memory",
			"4294967296",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_service_plan",
			"max_storage",
			"536870912",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_service_plan",
			"provision_type_code",
			"arm",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_service_plan",
			"custom_max_storage",
			"true",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_service_plan",
			"cores_per_socket",
			"1",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_service_plan",
			"config_ranges.min_storage",
			"268435456",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_service_plan.example_service_plan",
			"config_ranges.max_storage",
			"536870912",
		),
	}

	checkFn := resource.ComposeAggregateTestCheckFunc(checks...)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             providerConfig + resourceConfig,
				ExpectNonEmptyPlan: false,
				Check:              checkFn,
				PlanOnly:           false,
			},
			{
				ImportState:       true,
				ImportStateVerify: true, // Check state post import
				ResourceName:      "hpe_morpheus_service_plan.example_service_plan",
				Check:             checkFn,
			},
		},
	})
}

// TestAccMorpheusServicePlanResourcePermissionsOk creates a private plan
// scoped to one tenant and one group (MORPH-21065), with a region code, a GPU
// limit and customizable data volumes; checks the plan is clean and the plan
// imports; opens it up (public, every group, tenants and region cleared);
// then recreates it as not editable and checks a change to a locked
// attribute is refused while a permission change is not.
func TestAccMorpheusServicePlanResourcePermissionsOk(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}

	name := acctest.RandomWithPrefix(t.Name())
	code := strings.ToLower(name)
	const rn = "hpe_morpheus_service_plan.scoped"

	// A tenant (with the tenant role it needs) and a group to scope the plan to.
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

	groupConfig, err := group.RenderGroupConfig(t, map[string]string{"Name": name, "Code": code})
	if err != nil {
		t.Fatal(err)
	}

	deps := testhelpers.ProviderBlock() + roleConfig + tenantConfig + groupConfig

	plan := func(extra string) string {
		return deps + `
resource "hpe_morpheus_service_plan" "scoped" {
  name                = "` + name + `"
  code                = "` + code + `"
  provision_type_code = "arm"
  max_memory          = 4294967296
  max_storage         = 536870912
  cores_per_socket    = 1
` + extra + `
}
`
	}

	scoped := `  visibility              = "private"
  tenant_ids              = [hpe_morpheus_tenant.example.id]
  resource_permissions    = { group_ids = [hpe_morpheus_group.example.id] }
  region_code             = "eu-north-1"
  max_gpus                = 2
  custom_max_data_storage = true`

	opened := `  visibility           = "public"
  resource_permissions = { all = true }
  max_gpus             = 4`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: plan(scoped),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(rn, "visibility", "private"),
					resource.TestCheckResourceAttr(rn, "tenant_ids.#", "1"),
					resource.TestCheckTypeSetElemAttrPair(rn, "tenant_ids.*", "hpe_morpheus_tenant.example", "id"),
					resource.TestCheckResourceAttr(rn, "resource_permissions.all", "false"),
					resource.TestCheckResourceAttr(rn, "resource_permissions.group_ids.#", "1"),
					resource.TestCheckTypeSetElemAttrPair(rn, "resource_permissions.group_ids.*", "hpe_morpheus_group.example", "id"),
					resource.TestCheckResourceAttr(rn, "region_code", "eu-north-1"),
					resource.TestCheckResourceAttr(rn, "max_gpus", "2"),
					resource.TestCheckResourceAttr(rn, "custom_max_data_storage", "true"),
					resource.TestCheckResourceAttr(rn, "editable", "true"),
				),
			},
			{
				Config:   plan(scoped),
				PlanOnly: true,
			},
			{
				ResourceName:      rn,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// Public, every group; the tenants and the region code are
				// removed from the configuration and cleared on the appliance.
				Config: plan(opened),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(rn, plancheck.ResourceActionUpdate),
						plancheck.ExpectKnownValue(rn, tfjsonpath.New("tenant_ids"), knownvalue.Null()),
						plancheck.ExpectKnownValue(rn, tfjsonpath.New("region_code"), knownvalue.Null()),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(rn, "visibility", "public"),
					resource.TestCheckNoResourceAttr(rn, "tenant_ids.#"),
					resource.TestCheckNoResourceAttr(rn, "region_code"),
					resource.TestCheckResourceAttr(rn, "resource_permissions.all", "true"),
					resource.TestCheckResourceAttr(rn, "resource_permissions.group_ids.#", "0"),
					resource.TestCheckResourceAttr(rn, "max_gpus", "4"),
				),
			},
			{
				Config:   plan(opened),
				PlanOnly: true,
			},
			{
				// Not editable: set on create only, so the plan is replaced.
				Config: plan(opened + "\n  editable = false"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(rn, plancheck.ResourceActionReplace),
					},
				},
				Check: resource.TestCheckResourceAttr(rn, "editable", "false"),
			},
			{
				// A change Morpheus would ignore is refused at plan time...
				Config:      plan(opened + "\n  editable = false\n  description = \"ignored\""),
				ExpectError: regexp.MustCompile(`service plan is not editable`),
			},
			{
				// ...while the permissions can still change.
				Config: plan(`  visibility           = "private"
  resource_permissions = { all = true }
  max_gpus             = 4
  editable             = false`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(rn, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.TestCheckResourceAttr(rn, "visibility", "private"),
			},
			{
				// Making the plan editable replaces it, so a locked attribute
				// can change in the same apply.
				Config: plan(opened + "\n  editable = true\n  description = \"replaced\""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(rn, plancheck.ResourceActionReplace),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(rn, "editable", "true"),
					resource.TestCheckResourceAttr(rn, "description", "replaced"),
				),
			},
		},
	})
}
