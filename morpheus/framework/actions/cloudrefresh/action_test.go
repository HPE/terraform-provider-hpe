// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cloudrefresh_test

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/HPE/terraform-provider-hpe/morpheus/framework/actions/actiontest"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/cloud"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers/capabilities"
	"github.com/HPE/terraform-provider-hpe/provider/adapter"
)

// TestAccMorpheusCloudRefreshActionOk creates a standard (manual) cloud whose
// lifecycle triggers the refresh action after create, waiting for the sync;
// the plan is clean afterwards, and a second action on the same cloud does
// not wait.
func TestAccMorpheusCloudRefreshActionOk(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}

	t.Parallel()

	name := acctest.RandomWithPrefix(t.Name())
	const rn = "hpe_morpheus_cloud.example"
	const act = "action.hpe_morpheus_cloud_refresh.sync"

	cloudConfig, err := cloud.RenderCloudGenericConfig(t, map[string]string{
		"Name":       name,
		"Code":       strings.ToLower(name),
		"Visibility": testhelpers.TenantVisibility(t),
	})
	if err != nil {
		t.Fatal(err)
	}

	// The lifecycle block goes inside the resource; the rendered example
	// ends with the resource's closing brace.
	withTrigger := strings.TrimSuffix(strings.TrimSpace(cloudConfig), "}") + `
  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [` + act + `]
    }
  }
}
`

	config := testhelpers.ProviderBlock() + testhelpers.WhoamiBlock() + withTrigger + `
action "hpe_morpheus_cloud_refresh" "sync" {
  config {
    cloud_id = ` + rn + `.id
    timeout  = "3m"
  }
}

# Invoked on demand only (terraform apply -invoke): queues the refresh and returns.
action "hpe_morpheus_cloud_refresh" "queue" {
  config {
    cloud_id = ` + rn + `.id
    wait     = false
  }
}
`

	resource.Test(t, resource.TestCase{
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{actiontest.RequireActions()},
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(rn, plancheck.ResourceActionCreate),
						actiontest.ExpectInvocation(act, rn),
					},
				},
				Check: resource.TestCheckResourceAttr(rn, "cloud_type_code", "standard"),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
		},
	})
}
