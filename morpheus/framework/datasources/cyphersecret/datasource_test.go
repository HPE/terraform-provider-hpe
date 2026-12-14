// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cyphersecret_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers/capabilities"
	"github.com/HPE/terraform-provider-hpe/provider/adapter"
)

// TestAccMorpheusCypherSecretDataSource reads back a secret the resource wrote
// (its write-only value included: the data source is how a value kept out of
// state is reached) and reports an unknown key clearly.
func TestAccMorpheusCypherSecretDataSource(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	key := acctest.RandomWithPrefix("TestAccMorpheusCypherSecret") + "/ds"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: testhelpers.ProviderBlock() + fmt.Sprintf(`
resource "hpe_morpheus_cypher_secret" "test" {
  key      = %q
  value_wo = "read-me"
  ttl      = 7200
}

data "hpe_morpheus_cypher_secret" "test" {
  key        = hpe_morpheus_cypher_secret.test.key
  depends_on = [hpe_morpheus_cypher_secret.test]
}
`, key),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("data.hpe_morpheus_cypher_secret.test", "id", "hpe_morpheus_cypher_secret.test", "id"),
					resource.TestCheckResourceAttr("data.hpe_morpheus_cypher_secret.test", "value", "read-me"),
					resource.TestCheckResourceAttr("data.hpe_morpheus_cypher_secret.test", "ttl", "7200"),
				),
			},
			{
				// An object-mode secret reads as value_json; value is null.
				Config: testhelpers.ProviderBlock() + fmt.Sprintf(`
resource "hpe_morpheus_cypher_secret" "obj" {
  key        = "%s-obj"
  value_json = jsonencode({ username = "svc", port = 8443 })
}

data "hpe_morpheus_cypher_secret" "obj" {
  key        = hpe_morpheus_cypher_secret.obj.key
  depends_on = [hpe_morpheus_cypher_secret.obj]
}
`, key),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.hpe_morpheus_cypher_secret.obj", "value_json", `{"port":8443,"username":"svc"}`),
					resource.TestCheckNoResourceAttr("data.hpe_morpheus_cypher_secret.obj", "value"),
				),
			},
			{
				Config: testhelpers.ProviderBlock() + `
data "hpe_morpheus_cypher_secret" "missing" {
  key = "TestAccMorpheusCypherSecret/no-such-key"
}
`,
				ExpectError: regexp.MustCompile(`no cypher secret at secret/TestAccMorpheusCypherSecret/no-such-key`),
			},
		},
	})
}
