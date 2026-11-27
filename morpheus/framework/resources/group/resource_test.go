// (C) Copyright 2025 Hewlett Packard Enterprise Development LP

package group_test

import (
	"os"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/group"
	sdkv2morpheus "github.com/HPE/terraform-provider-hpe/morpheus/sdkv2"
	"github.com/HPE/terraform-provider-hpe/morpheus/sdkv2/resources/integration"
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

// Tests that our example file template used for docs is a valid config
func TestAccMorpheusGroupResourceExampleOk(t *testing.T) {
	defer testhelpers.RecordResult(t)

	capabilities.MustHaveOrSkip(t, capabilities.All)

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}

	providerConfig := testhelpers.ProviderBlock()

	name := acctest.RandomWithPrefix(t.Name())
	code := strings.ToLower(name)

	resourceConfig, err := group.RenderGroupConfig(
		t,
		map[string]string{
			"Name": name,
			"Code": code,
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	checks := []resource.TestCheckFunc{
		resource.TestCheckResourceAttr(
			"hpe_morpheus_group.example",
			"name",
			name,
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_group.example",
			"code",
			code,
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_group.example",
			"location",
			"here",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_group.example",
			"labels.#",
			"2",
		),
		resource.TestCheckTypeSetElemAttr(
			"hpe_morpheus_group.example",
			"labels.*",
			"aLabel1",
		),
		resource.TestCheckTypeSetElemAttr(
			"hpe_morpheus_group.example",
			"labels.*",
			"aLabel2",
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
				ResourceName:      "hpe_morpheus_group.example",
				Check:             checkFn,
			},
		},
	})
}

func TestAccMorpheusGroupResourceUpdateOk(t *testing.T) {
	defer testhelpers.RecordResult(t)

	capabilities.MustHaveOrSkip(t, capabilities.All)

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}

	providerConfig := testhelpers.ProviderBlock()
	name := acctest.RandomWithPrefix(t.Name())
	code := strings.ToLower(name)

	baseChecks := []resource.TestCheckFunc{
		resource.TestCheckResourceAttr(
			"hpe_morpheus_group.test",
			"name",
			name,
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_group.test",
			"code",
			code,
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_group.test",
			"location",
			"here",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_group.test",
			"labels.#",
			"2",
		),
		resource.TestCheckTypeSetElemAttr(
			"hpe_morpheus_group.test",
			"labels.*",
			"Label1",
		),
		resource.TestCheckTypeSetElemAttr(
			"hpe_morpheus_group.test",
			"labels.*",
			"Label2",
		),
	}

	checkFn := resource.ComposeAggregateTestCheckFunc(
		baseChecks...,
	)

	updateChecks := []resource.TestCheckFunc{
		resource.TestCheckResourceAttr(
			"hpe_morpheus_group.test",
			"name",
			name+"-changed",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_group.test",
			"code",
			code+"-changed",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_group.test",
			"location",
			"here-changed",
		),
		resource.TestCheckResourceAttr(
			"hpe_morpheus_group.test",
			"labels.#",
			"3",
		),
	}

	checkUpdateFn := resource.ComposeAggregateTestCheckFunc(
		updateChecks...,
	)
	_ = checkUpdateFn

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + `
resource "hpe_morpheus_group" "test" {
  name = "` + name + `"
  location = "here"
  code = "` + code + `"
  labels = ["Label1", "Label2"]
	cloud_ids = [1]
}`,
				Check:    checkFn,
				PlanOnly: false,
			},
			{
				Config: providerConfig + `
# checks plan has no effect
resource "hpe_morpheus_group" "test" {
	name = "` + name + `"
	location = "here"
	code = "` + code + `"
	labels = ["Label1", "Label2"]
	cloud_ids = [1]
}`,
				Check:              checkFn,
				ExpectNonEmptyPlan: false,
				PlanOnly:           true,
			},
			{
				Config: providerConfig + `
# checks plan detects cloud_ids change
resource "hpe_morpheus_group" "test" {
	name = "` + name + `-changed"
	location = "here"
	code = "` + code + `"
	labels = ["Label1", "Label2"]
	cloud_ids = []
}`,
				ExpectNonEmptyPlan: true,
				PlanOnly:           true,
			},
			{
				Config: providerConfig + `
# checks plan detects change to labels
resource "hpe_morpheus_group" "test" {
	name = "` + name + `"
	location = "here"
	code = "` + code + `"
	labels = ["Label1", "Label2", "env:blah"]
	cloud_ids = [1]
}`,
				ExpectNonEmptyPlan: true,
				PlanOnly:           true,
			},
			{
				Config: providerConfig + `
# checks plan detects name change
resource "hpe_morpheus_group" "test" {
	name = "` + name + `-changed"
	location = "here"
	code = "` + code + `"
	labels = ["Label1", "Label2"]
	cloud_ids = [1]
}`,
				ExpectNonEmptyPlan: true,
				PlanOnly:           true,
			},
			{
				Config: providerConfig + `
# checks plan detects code change
resource "hpe_morpheus_group" "test" {
	name = "` + name + `"
	location = "here"
	code = "` + code + `-changed"
	labels = ["Label1", "Label2"]
	cloud_ids = [1]
}`,
				ExpectNonEmptyPlan: true,
				PlanOnly:           true,
			},
			{
				Config: providerConfig + `
# checks plan detects code set to null
resource "hpe_morpheus_group" "test" {
	name = "` + name + `"
	location = "here"
	# code = "` + code + `-changed"
	labels = ["Label1", "Label2"]
	cloud_ids = [1]
}`,
				ExpectNonEmptyPlan: true,
				PlanOnly:           true,
			},
			{
				Config: providerConfig + `
# checks plan detects location change
resource "hpe_morpheus_group" "test" {
	name = "` + name + `"
	location = "there"
	code = "` + code + `"
	labels = ["Label1", "Label2"]
	cloud_ids = [1]
}`,
				ExpectNonEmptyPlan: true,
				PlanOnly:           true,
			},
			{
				Config: providerConfig + `
# checks plan detects location set to null
resource "hpe_morpheus_group" "test" {
	name = "` + name + `"
	# location = "here"
	code = "` + code + `"
	labels = ["Label1", "Label2"]
	cloud_ids = [1]
}`,
				ExpectNonEmptyPlan: true,
				PlanOnly:           true,
			},
			{
				Config: providerConfig + `
# checks apply of changes to all changeable fields
resource "hpe_morpheus_group" "test" {
	name = "` + name + `-changed"
	location = "here-changed"
	code = "` + code + `-changed"
	labels = ["Label1", "Label2", "Label3"]
	cloud_ids = [1]
}`,
				Check:    checkUpdateFn,
				PlanOnly: false,
			},
			{
				Config: providerConfig + `
# checks plan has no effect
resource "hpe_morpheus_group" "test" {
	name = "` + name + `-changed"
	location = "here-changed"
	code = "` + code + `-changed"
	labels = ["Label1", "Label2", "Label3"]
	cloud_ids = [1]
}`,
				Check:              checkUpdateFn,
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
			},
		},
	})
}

func TestAccMorpheusGroupResourceRequiredAttrsOk(t *testing.T) {
	defer testhelpers.RecordResult(t)

	capabilities.MustHaveOrSkip(t, capabilities.All)

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}

	name := acctest.RandomWithPrefix(t.Name())

	providerConfig := testhelpers.ProviderBlock()

	resourceConfig := `
resource "hpe_morpheus_group" "example_required" {
  name = "` + name + `"
}
`
	checks := []resource.TestCheckFunc{
		// required
		resource.TestCheckResourceAttr(
			"hpe_morpheus_group.example_required",
			"name",
			name,
		),
		// checks for optional
		resource.TestCheckNoResourceAttr(
			"hpe_morpheus_group.example_required",
			"location",
		),
		resource.TestCheckNoResourceAttr(
			"hpe_morpheus_group.example_required",
			"code",
		),
		resource.TestCheckNoResourceAttr(
			"hpe_morpheus_group.example_required",
			"labels",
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
				ResourceName:      "hpe_morpheus_group.example_required",
				Check:             checkFn,
			},
		},
	})
}

// TestAccMorpheusGroupResourceIntegrationsOk sets a group's configuration
// management integration (an Ansible integration created for the test) and
// CMDB discovery, changes the flag and clears the integration in place, and
// imports the group with its settings.
func TestAccMorpheusGroupResourceIntegrationsOk(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}

	t.Parallel()

	name := acctest.RandomWithPrefix(t.Name())

	ansible, err := integration.RenderIntegrationAnsibleConfig(t, map[string]string{
		"Name": name,
	})
	if err != nil {
		t.Fatal(err)
	}

	render := func(settings string) string {
		return testhelpers.ProviderBlock() + ansible + `
resource "hpe_morpheus_group" "integrations" {
  name = "` + name + `"
` + settings + `
}
`
	}

	resourceName := "hpe_morpheus_group.integrations"
	withIntegration := `  config_management_integration_id = hpe_morpheus_integration_ansible.tf_example_ansible_integration.id
  cmdb_discovery                   = true`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), sdkv2morpheus.Provider()),
		Steps: []resource.TestStep{
			{
				Config: render(withIntegration),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(resourceName, "config_management_integration_id",
						"hpe_morpheus_integration_ansible.tf_example_ansible_integration", "id"),
					resource.TestCheckResourceAttr(resourceName, "cmdb_discovery", "true"),
					resource.TestCheckNoResourceAttr(resourceName, "dns_integration_id"),
				),
			},
			{
				Config:   render(withIntegration),
				PlanOnly: true,
			},
			{
				ResourceName:      resourceName,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// Integration removed (cleared with "" on the appliance). Discovery
				// is no longer configured and has no default, so it keeps the
				// value the group has.
				Config: render(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(resourceName, "config_management_integration_id"),
					resource.TestCheckResourceAttr(resourceName, "cmdb_discovery", "true"),
				),
			},
			{
				// Switched off only when the configuration says so.
				Config: render("  cmdb_discovery = false"),
				Check:  resource.TestCheckResourceAttr(resourceName, "cmdb_discovery", "false"),
			},
			{
				Config:   render("  cmdb_discovery = false"),
				PlanOnly: true,
			},
		},
	})
}
