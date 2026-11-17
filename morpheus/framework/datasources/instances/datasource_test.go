// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package instances_test

import (
	"fmt"
	"os"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/HPE/terraform-provider-hpe/morpheus/framework/datasources/instances"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/instance"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers/capabilities"
	"github.com/HPE/terraform-provider-hpe/provider/adapter"
)

// The filtering, conversion and parameter mapping are covered by the internal
// unit tests, which run in under a second and can force cases a live appliance
// will not reliably produce.
//
// The live check provisions one instance and reads it back through the data
// source several ways. Provisioning is slow, so a single instance serves every
// step: the published example rendered against it, then the arguments the
// example does not cover, and finally the negative cases that prove a filter
// is applied rather than ignored — an ignored argument returns the instance
// where an applied one must not.

// TestMain lets the test harness aggregate results for CI, as the other
// acceptance test files in this repository do.
func TestMain(m *testing.M) {
	code := m.Run()
	testhelpers.WriteMergedResults()
	os.Exit(code)
}

func TestAccMorpheusInstancesDataSource(t *testing.T) {
	defer testhelpers.RecordResult(t)

	capabilities.MustHaveOrSkip(t, capabilities.All)

	t.Parallel()

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}

	providerConfig := testhelpers.ProviderBlock()

	name := acctest.RandomWithPrefix(t.Name())
	label := acctest.RandomWithPrefix("label")

	resourceConfig, err := instance.RenderInstanceConfig(t, map[string]string{
		"Name":   name,
		"Labels": testhelpers.HCLQuote(label),
	})
	if err != nil {
		t.Fatal(err)
	}

	// The example, pointed at the provisioned instance: its ids for the known
	// read, its cloud and status for the server-side read, and its exact name
	// for the filter block.
	exampleConfig, err := instances.RenderConfig(t, map[string]string{
		"InstanceIds": "[hpe_morpheus_instance.example.id]",
		"CloudId":     "data.hpe_morpheus_cloud.vme_cloud.id",
		"Status":      "running",
		"NamePattern": "^" + regexp.QuoteMeta(name) + "$",
	})
	if err != nil {
		t.Fatal(err)
	}

	const ds = "data.hpe_morpheus_instances."

	// The element carries what the singular data source reports for the same
	// instance, which is what makes the two interchangeable.
	elementChecks := func(addr string) resource.TestCheckFunc {
		return resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(addr, "instances.#", "1"),
			resource.TestCheckResourceAttr(addr, "instances.0.name", name),
			resource.TestCheckResourceAttr(addr, "instances.0.status", "running"),
			resource.TestCheckResourceAttr(addr, "instances.0.environment", "dev"),
			resource.TestCheckResourceAttr(addr, "instances.0.labels.#", "1"),
			resource.TestCheckResourceAttr(addr, "instances.0.labels.0", label),
			resource.TestCheckResourceAttrSet(addr, "instances.0.uuid"),
			resource.TestCheckResourceAttrSet(addr, "instances.0.date_created"),
			resource.TestCheckResourceAttrSet(addr, "instances.0.tenant_id"),
			resource.TestCheckResourceAttrSet(addr, "instances.0.created_by.username"),
			resource.TestCheckResourceAttr(addr, "instances.0.servers.#", "1"),
			resource.TestCheckResourceAttr(addr, "instances.0.containers.#", "1"),
			testhelpers.CheckResourceAttrEqual(
				addr, "instances.0.id",
				"hpe_morpheus_instance.example", "id"),
			testhelpers.CheckResourceAttrEqual(
				addr, "instances.0.plan.id",
				"hpe_morpheus_instance.example", "plan_id"),
			testhelpers.CheckResourceAttrEqual(
				addr, "instances.0.instance_type.id",
				"hpe_morpheus_instance.example", "instance_type_id"),
			testhelpers.CheckResourceAttrEqual(
				addr, "instances.0.layout.id",
				"hpe_morpheus_instance.example", "layout_id"),
			testhelpers.CheckResourceAttrEqual(
				addr, "instances.0.cloud.id",
				"hpe_morpheus_instance.example", "cloud_id"),
			testhelpers.CheckResourceAttrEqual(
				addr, "instances.0.group.id",
				"hpe_morpheus_instance.example", "group_id"),
			resource.TestCheckResourceAttrPair(
				addr, "instances.0.cloud.name",
				"data.hpe_morpheus_cloud.vme_cloud", "name"),
			resource.TestCheckResourceAttrPair(
				addr, "instances.0.plan.name",
				"data.hpe_morpheus_service_plan.vme_plan", "name"),
		)
	}

	// Arguments the example does not exercise, each reading the one instance
	// by a different server-side route. uuid is taken from the known read, so
	// it also proves that element is usable as an input.
	argumentsConfig := fmt.Sprintf(`
data "hpe_morpheus_instances" "by_uuid" {
  uuid = [one(data.hpe_morpheus_instances.known.instances).uuid]
}

data "hpe_morpheus_instances" "by_phrase" {
  phrase = %[1]q
}

# Any of several labels matches; the instance carries only the first.
data "hpe_morpheus_instances" "by_label" {
  labels = [%[2]q, "%[2]s-other"]
}

# Every label given must be present: the one it carries alone qualifies.
data "hpe_morpheus_instances" "by_all_labels" {
  instance_id = [hpe_morpheus_instance.example.id]
  all_labels  = [%[2]q]
}

data "hpe_morpheus_instances" "by_group_and_type" {
  group_id      = hpe_morpheus_instance.example.group_id
  instance_type = one(data.hpe_morpheus_instances.known.instances).instance_type.code
  environment   = "dev"
}

data "hpe_morpheus_instances" "by_plan_code" {
  instance_id = [hpe_morpheus_instance.example.id]
  plan_code   = [one(data.hpe_morpheus_instances.known.instances).plan.code]
}

data "hpe_morpheus_instances" "by_display_name_block" {
  instance_id = [hpe_morpheus_instance.example.id]

  filter {
    name   = "display_name"
    values = [%[3]q]
  }

  filter {
    name   = "cloud_id"
    values = ["^${hpe_morpheus_instance.example.cloud_id}$"]
  }
}

# An instance is updated no earlier than it is created, so its own creation
# time is a lower bound that keeps it. The server recognises only a few
# timestamp shapes and silently applies no filter to the rest; the value is
# normalised before it is sent, which the future bound below also relies on.
data "hpe_morpheus_instances" "by_last_updated" {
  instance_id  = [hpe_morpheus_instance.example.id]
  last_updated = one(data.hpe_morpheus_instances.known.instances).date_created
}
`, name, label, "^"+regexp.QuoteMeta(name)+"$")

	// Each of these would return the instance if the argument or block were
	// ignored; an applied one returns nothing.
	negativeConfig := fmt.Sprintf(`
data "hpe_morpheus_instances" "wrong_status" {
  instance_id = [hpe_morpheus_instance.example.id]
  status      = "stopped"
}

data "hpe_morpheus_instances" "wrong_environment" {
  instance_id = [hpe_morpheus_instance.example.id]
  environment = "production"
}

data "hpe_morpheus_instances" "wrong_label" {
  instance_id = [hpe_morpheus_instance.example.id]
  labels      = [%[1]q]
}

# Requiring a label the instance does not carry alongside one it does.
data "hpe_morpheus_instances" "missing_one_of_all_labels" {
  instance_id = [hpe_morpheus_instance.example.id]
  all_labels  = [%[3]q, %[1]q]
}

data "hpe_morpheus_instances" "wrong_block" {
  instance_id = [hpe_morpheus_instance.example.id]

  filter {
    name   = "name"
    values = ["^no-such-instance-%[2]s$"]
  }
}

data "hpe_morpheus_instances" "deleted_only" {
  instance_id = [hpe_morpheus_instance.example.id]
  deleted     = true
}

# A bound in the future, given with an offset and a fraction: were the value
# forwarded as written the server would not recognise it, drop the filter and
# return the instance.
data "hpe_morpheus_instances" "updated_in_the_future" {
  instance_id  = [hpe_morpheus_instance.example.id]
  last_updated = "2099-01-01T01:00:00.5+01:00"
}
`, label+"-other", name, label)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(
			t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: providerConfig + resourceConfig,
			},
			{
				Config: providerConfig + resourceConfig + exampleConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					elementChecks(ds+"known"),
					elementChecks(ds+"by_name"),
					// The cloud holds whatever else is running; the provisioned
					// instance must be among it, and every element must honour
					// the server-side status.
					checkSetContainsID(ds+"running_in_cloud", "hpe_morpheus_instance.example"),
					checkEveryElementAttr(ds+"running_in_cloud", "status", "running"),
					checkEveryElementAttr(ds+"running_in_cloud", "cloud.name",
						testhelpers.HVMCloudName(t)),
				),
			},
			{
				Config: providerConfig + resourceConfig + exampleConfig + argumentsConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					elementChecks(ds+"by_uuid"),
					elementChecks(ds+"by_phrase"),
					elementChecks(ds+"by_label"),
					elementChecks(ds+"by_all_labels"),
					elementChecks(ds+"by_group_and_type"),
					elementChecks(ds+"by_plan_code"),
					elementChecks(ds+"by_display_name_block"),
					elementChecks(ds+"by_last_updated"),
				),
			},
			{
				Config: providerConfig + resourceConfig + exampleConfig + negativeConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ds+"wrong_status", "instances.#", "0"),
					resource.TestCheckResourceAttr(ds+"wrong_environment", "instances.#", "0"),
					resource.TestCheckResourceAttr(ds+"wrong_label", "instances.#", "0"),
					resource.TestCheckResourceAttr(ds+"missing_one_of_all_labels", "instances.#", "0"),
					resource.TestCheckResourceAttr(ds+"wrong_block", "instances.#", "0"),
					resource.TestCheckResourceAttr(ds+"deleted_only", "instances.#", "0"),
					resource.TestCheckResourceAttr(ds+"updated_in_the_future", "instances.#", "0"),
				),
			},
		},
	})
}

// An unknown filter field and an invalid expression are refused by the
// provider before anything is fetched, so neither needs an appliance beyond
// what the provider block requires.
func TestAccMorpheusInstancesDataSourceRejectsBadFilter(t *testing.T) {
	defer testhelpers.RecordResult(t)

	capabilities.MustHaveOrSkip(t, capabilities.All)

	t.Parallel()

	providerConfig := testhelpers.ProviderBlock()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(
			t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: providerConfig + `
data "hpe_morpheus_instances" "bad_field" {
  filter {
    name   = "hostname"
    values = ["x"]
  }
}
`,
				ExpectError: regexp.MustCompile(`Attribute filter\[.*\]\.name value must be one of`),
			},
			{
				Config: providerConfig + `
data "hpe_morpheus_instances" "bad_regexp" {
  filter {
    name   = "name"
    values = ["("]
  }
}
`,
				ExpectError: regexp.MustCompile(`invalid regular expression "\(" for filter "name"`),
			},
			{
				Config: providerConfig + `
data "hpe_morpheus_instances" "bad_last_updated" {
  last_updated = "yesterday"
}
`,
				ExpectError: regexp.MustCompile(`invalid last_updated "yesterday"`),
			},
		},
	})
}

// checkSetContainsID asserts that one element of the data source's instances
// set has the id of the given resource.
func checkSetContainsID(dsAddr, resAddr string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		res, ok := s.RootModule().Resources[resAddr]
		if !ok {
			return fmt.Errorf("resource %s not found in state", resAddr)
		}

		want := res.Primary.ID

		ds, ok := s.RootModule().Resources[dsAddr]
		if !ok {
			return fmt.Errorf("data source %s not found in state", dsAddr)
		}

		idKey := regexp.MustCompile(`^instances\.\d+\.id$`)

		for key, value := range ds.Primary.Attributes {
			if idKey.MatchString(key) && value == want {
				return nil
			}
		}

		return fmt.Errorf("%s: no element with id %s among %s instances",
			dsAddr, want, ds.Primary.Attributes["instances.#"])
	}
}

// checkEveryElementAttr asserts that every element of the data source's
// instances set has the given value for an attribute, and that there is at
// least one element — a vacuous pass would hide an over-narrowed fetch.
func checkEveryElementAttr(dsAddr, attr, want string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		ds, ok := s.RootModule().Resources[dsAddr]
		if !ok {
			return fmt.Errorf("data source %s not found in state", dsAddr)
		}

		attrKey := regexp.MustCompile(`^instances\.\d+\.` + regexp.QuoteMeta(attr) + `$`)
		matched := 0

		for key, value := range ds.Primary.Attributes {
			if !attrKey.MatchString(key) {
				continue
			}

			matched++

			if value != want {
				return fmt.Errorf("%s: %s = %q, want %q", dsAddr, key, value, want)
			}
		}

		if matched == 0 {
			return fmt.Errorf("%s: no element carries %s", dsAddr, attr)
		}

		return nil
	}
}
