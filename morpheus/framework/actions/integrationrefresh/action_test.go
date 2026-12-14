// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package integrationrefresh_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/HPE/terraform-provider-hpe/morpheus/framework/actions/actiontest"
	sdkv2morpheus "github.com/HPE/terraform-provider-hpe/morpheus/sdkv2"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers/capabilities"
	"github.com/HPE/terraform-provider-hpe/provider/adapter"
)

// TestAccMorpheusIntegrationRefreshActionOk creates a Git integration (an
// sdkv2 resource) whose lifecycle triggers the refresh action after create
// and after update, waiting for each sync: the action is a framework
// construct and the trigger is evaluated by Terraform, so the plugin the
// resource belongs to does not matter. The plan is clean when nothing
// changes, and an update triggers the action again.
func TestAccMorpheusIntegrationRefreshActionOk(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}

	t.Parallel()

	name := acctest.RandomWithPrefix(t.Name())
	const rn = "hpe_morpheus_integration_git.repo"
	const act = "action.hpe_morpheus_integration_refresh.repo"

	render := func(caching string) string {
		return testhelpers.ProviderBlock() + `
resource "hpe_morpheus_integration_git" "repo" {
  name               = "` + name + `"
  enabled            = true
  url                = "https://github.com/gomorpheus/morpheus-automation-examples.git"
  default_branch     = "main"
  enable_git_caching = ` + caching + `

  lifecycle {
    action_trigger {
      events  = [after_create, after_update]
      actions = [` + act + `]
    }
  }
}

action "hpe_morpheus_integration_refresh" "repo" {
  config {
    integration_id = ` + rn + `.id
    timeout        = "3m"
  }
}
`
	}

	resource.Test(t, resource.TestCase{
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{actiontest.RequireActions()},
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), sdkv2morpheus.Provider()),
		Steps: []resource.TestStep{
			{
				Config: render("true"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(rn, plancheck.ResourceActionCreate),
						actiontest.ExpectInvocation(act, rn),
					},
				},
				Check: resource.TestCheckResourceAttr(rn, "name", name),
			},
			{
				Config:   render("true"),
				PlanOnly: true,
			},
			{
				Config: render("false"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(rn, plancheck.ResourceActionUpdate),
						actiontest.ExpectInvocation(act, rn),
					},
				},
				Check: resource.TestCheckResourceAttr(rn, "enable_git_caching", "false"),
			},
		},
	})
}
