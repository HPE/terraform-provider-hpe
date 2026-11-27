// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cloud_test

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers/capabilities"
	"github.com/HPE/terraform-provider-hpe/provider/adapter"
)

// TestAccMorpheusCloudEmptyStringAttributes: a configuration-map attribute
// set to "" is "" in state after a create, an update of another attribute
// (guidance_mode, as the customer did) and a refresh -- Morpheus stores it
// as unset, which the read used to map to null, failing every apply with
// "inconsistent result after apply" (MORPH-21042). Omitting it still reads
// back null.
func TestAccMorpheusCloudEmptyStringAttributes(t *testing.T) {
	defer testhelpers.RecordResult(t)

	capabilities.MustHaveOrSkip(t, capabilities.All)

	name := acctest.RandomWithPrefix(t.Name())
	const rn = "hpe_morpheus_cloud.test"

	config := func(guidance string) string {
		return testhelpers.ProviderBlock() + testhelpers.WhoamiBlock() + fmt.Sprintf(`
resource "hpe_morpheus_cloud" "test" {
  name            = %q
  tenant_id       = data.hpe_morpheus_whoami.current.tenant_id
  group_id        = 1
  cloud_type_code = "standard"
  visibility      = "private"
  guidance_mode   = %q

  appliance_url    = ""
  data_center_name = ""

  config = {
    certificateProvider = "internal"
  }
}
`, name, guidance)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: config("off"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(rn, "appliance_url", ""),
					resource.TestCheckResourceAttr(rn, "data_center_name", ""),
					resource.TestCheckNoResourceAttr(rn, "external_id"),
				),
			},
			{Config: config("off"), PlanOnly: true},
			{
				Config: config("manual"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(rn, "guidance_mode", "manual"),
					resource.TestCheckResourceAttr(rn, "appliance_url", ""),
					resource.TestCheckResourceAttr(rn, "data_center_name", ""),
				),
			},
			{Config: config("manual"), PlanOnly: true},
		},
	})
}
