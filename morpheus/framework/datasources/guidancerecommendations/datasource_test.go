// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package guidancerecommendations_test

import (
	"os"
	"testing"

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

// TestAccMorpheusGuidanceRecommendationsDataSourceOk lists the appliance's
// recommendations, unfiltered and filtered. A lab appliance usually has none,
// so the check is that the listing reads and the filters are accepted; the
// item mapping is pinned by the unit test against a fake appliance.
func TestAccMorpheusGuidanceRecommendationsDataSourceOk(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	t.Parallel()

	config := testhelpers.ProviderBlock() + `
data "hpe_morpheus_guidance_recommendations" "open" {}

data "hpe_morpheus_guidance_recommendations" "all" {
  state = "any"
}

data "hpe_morpheus_guidance_recommendations" "ignored" {
  state = "ignored"
}

data "hpe_morpheus_guidance_recommendations" "resize" {
  type     = "Sizing"
  severity = "warning"
  state    = "any"
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("data.hpe_morpheus_guidance_recommendations.open", "recommendations.#"),
					resource.TestCheckResourceAttrSet("data.hpe_morpheus_guidance_recommendations.all", "recommendations.#"),
					resource.TestCheckResourceAttrSet("data.hpe_morpheus_guidance_recommendations.ignored", "recommendations.#"),
					resource.TestCheckResourceAttrSet("data.hpe_morpheus_guidance_recommendations.resize", "recommendations.#"),
				),
			},
		},
	})
}
