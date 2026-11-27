// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package priceset_test

import (
	"os"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	sdkv2morpheus "github.com/HPE/terraform-provider-hpe/morpheus/sdkv2"
	"github.com/HPE/terraform-provider-hpe/morpheus/sdkv2/resources/plan"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers/capabilities"
	"github.com/HPE/terraform-provider-hpe/provider/adapter"
)

func TestMain(m *testing.M) {
	code := testhelpers.TestMain(m)
	testhelpers.WriteMergedResults()
	os.Exit(code)
}

// TestAccMorpheusPriceSetDataSourceOk creates a price and a price set holding
// it, and reads the set back by name, by code and by id with its prices.
func TestAccMorpheusPriceSetDataSourceOk(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}

	t.Parallel()

	name := acctest.RandomWithPrefix(t.Name())
	code := strings.ToLower(name)

	priceConfig, err := plan.RenderPriceConfig(t, map[string]string{
		"Name": name,
		"Code": code,
		"Cost": "12.5",
	})
	if err != nil {
		t.Fatal(err)
	}

	setConfig, err := plan.RenderPriceSetConfig(t, map[string]string{
		"Name":     name,
		"Code":     code,
		"PriceIds": "[hpe_morpheus_price.example.id]",
	})
	if err != nil {
		t.Fatal(err)
	}

	config := testhelpers.ProviderBlock() + testhelpers.WhoamiBlock() + priceConfig + setConfig + `
data "hpe_morpheus_price_set" "by_name" {
  name = hpe_morpheus_price_set.example.name
}

data "hpe_morpheus_price_set" "by_code" {
  code = hpe_morpheus_price_set.example.code
}

data "hpe_morpheus_price_set" "by_id" {
  id = hpe_morpheus_price_set.example.id
}
`

	byName := "data.hpe_morpheus_price_set.by_name"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), sdkv2morpheus.Provider()),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(byName, "id", "hpe_morpheus_price_set.example", "id"),
					resource.TestCheckResourceAttr(byName, "code", code),
					resource.TestCheckResourceAttr(byName, "type", "fixed"),
					resource.TestCheckResourceAttr(byName, "price_unit", "minute"),
					resource.TestCheckResourceAttr(byName, "region_code", "us-west-2"),
					resource.TestCheckResourceAttr(byName, "prices.#", "1"),
					resource.TestCheckResourceAttr(byName, "prices.0.code", code),
					resource.TestCheckResourceAttr(byName, "prices.0.cost", "12.5"),
					resource.TestCheckResourceAttr(byName, "prices.0.currency", "USD"),
					resource.TestCheckResourceAttrPair(
						byName, "prices.0.tenant_id", "data.hpe_morpheus_whoami.current", "tenant_id"),
					resource.TestCheckResourceAttr("data.hpe_morpheus_price_set.by_code", "name", name),
					resource.TestCheckResourceAttr("data.hpe_morpheus_price_set.by_id", "name", name),
				),
			},
		},
	})
}
