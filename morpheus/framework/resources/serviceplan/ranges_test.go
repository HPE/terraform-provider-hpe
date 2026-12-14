// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package serviceplan_test

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers/capabilities"
	"github.com/HPE/terraform-provider-hpe/provider/adapter"
)

// TestAccMorpheusServicePlanEditedOutOfBand: a plan whose configuration sets no
// config_ranges, and whose config.ranges on the appliance is an object of
// empty members -- what a save in the Morpheus UI with the range fields left
// empty leaves behind. The plan must be empty, and an apply of another
// attribute must not end with ".config_ranges: was null, but now
// cty.ObjectVal(...)" (MORPH-21044).
//
// The plan is created through the API and imported, not created by the
// resource and then edited. The API merges ranges into a plan's config only
// when the config already has a ranges object, or has nothing at all: a plan
// the resource creates carries its size types and no ranges, so an edit
// through the API is dropped and the appliance never reaches the state under
// test. Only the UI's own save, or a plan created with no config, gets there,
// so the test builds the latter and checks that the appliance holds it.
func TestAccMorpheusServicePlanEditedOutOfBand(t *testing.T) {
	defer testhelpers.RecordResult(t)

	capabilities.MustHaveOrSkip(t, capabilities.All)

	name := acctest.RandomWithPrefix("TestAccMorpheusServicePlan")
	code := strings.ToLower(name)
	const rn = "hpe_morpheus_service_plan.oob"

	// No size types here: the plan was created with no config, and setting
	// them would be a change of its own.
	config := func(description string) string {
		return testhelpers.ProviderBlock() + fmt.Sprintf(`
resource "hpe_morpheus_service_plan" "oob" {
  name                = %q
  code                = %q
  description         = %q
  max_memory          = 4294967296
  max_storage         = 0
  cores_per_socket    = 1
  provision_type_code = "arm"
}
`, name, code, description)
	}

	planID := createPlanWithEmptyRanges(t, name, code, "created outside terraform")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				// Adopt the plan as it is: the all-empty ranges read as no
				// config_ranges, not as a block of nulls.
				Config:             config("created outside terraform"),
				ResourceName:       rn,
				ImportState:        true,
				ImportStateId:      strconv.FormatInt(planID, 10),
				ImportStatePersist: true,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("imported %d resources, want 1", len(states))
					}

					for key := range states[0].Attributes {
						if strings.HasPrefix(key, "config_ranges.") {
							return fmt.Errorf("imported %s: all-empty ranges were read as a config_ranges block", key)
						}
					}

					return nil
				},
			},
			{
				// The apply the defect broke: another attribute changes, and
				// the read-back of the all-empty ranges must still be null.
				Config: config("edited by terraform"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(rn, "description", "edited by terraform"),
					resource.TestCheckNoResourceAttr(rn, "config_ranges.%"),
				),
			},
			{Config: config("edited by terraform"), PlanOnly: true},
		},
	})
}

// createPlanWithEmptyRanges creates a service plan through the API whose
// config.ranges is an object of empty members, as a save in the Morpheus UI
// with the range fields left empty leaves it, and fails the test unless the
// appliance really holds that. It returns the plan's id and removes the plan
// when the test ends, should the resource not have done so.
func createPlanWithEmptyRanges(t *testing.T, name, code, description string) int64 {
	t.Helper()

	ctx := context.Background()

	client, err := testhelpers.NewClientForServer(ctx, "")
	if err != nil {
		t.Fatal(err)
	}

	status := func(hresp *http.Response) string {
		if hresp == nil {
			return ""
		}

		return hresp.Status
	}

	found, hresp, err := client.ProvisioningAPI.ListProvisionTypes(ctx).Code("arm").Execute()
	if err != nil || found == nil {
		t.Fatalf("looking up the arm provision type: %v %s", err, status(hresp))
	}

	var provisionType *int64

	for _, pt := range found.ProvisionTypes {
		if pt.Code != nil && *pt.Code == "arm" && pt.Id != nil {
			provisionType = pt.Id
		}
	}

	if provisionType == nil {
		t.Fatal("the appliance has no arm provision type")
	}

	// The plan is created with no config at all, the one state in which the
	// API accepts ranges for a plan that has none.
	plan := sdk.AddServicePlansRequestServicePlan{
		Name:           name,
		Code:           code,
		Description:    &description,
		MaxMemory:      4294967296,
		MaxStorage:     0,
		CoresPerSocket: sdk.PtrInt64(1),
		ProvisionType:  sdk.AddServicePlansRequestServicePlanProvisionType{Id: *provisionType},
	}

	created, hresp, err := client.ServicePlansAPI.AddServicePlans(ctx).
		AddServicePlansRequest(sdk.AddServicePlansRequest{ServicePlan: plan}).Execute()
	if err != nil || created == nil || created.Id == nil {
		t.Fatalf("creating service plan %s: %v %s", name, err, status(hresp))
	}

	id := *created.Id

	t.Cleanup(func() {
		// Already gone when the test's own destroy removed it.
		_, _, _ = client.ServicePlansAPI.RemoveServicePlans(ctx, id).Execute()
	})

	empty := ""
	ranges := sdk.UpdateServicePlansRequestServicePlanConfigRanges{}
	ranges.AdditionalProperties = map[string]interface{}{
		"minMemory": empty, "maxMemory": empty, "minCores": empty, "maxCores": empty,
		"minStorage": empty, "maxStorage": empty,
	}

	// Only the ranges: the point is what the UI's save leaves behind in
	// config.ranges, not a change Terraform should see as drift.
	req := sdk.UpdateServicePlansRequest{ServicePlan: sdk.UpdateServicePlansRequestServicePlan{
		Config: &sdk.UpdateServicePlansRequestServicePlanConfig{Ranges: &ranges},
	}}

	if _, hresp, err := client.ServicePlansAPI.UpdateServicePlans(ctx, id).UpdateServicePlansRequest(req).Execute(); err != nil {
		t.Fatalf("giving service plan %d empty ranges: %v %s", id, err, status(hresp))
	}

	// The test is only worth something if the appliance holds what the UI
	// leaves: a config.ranges object whose members are all empty. Had the
	// ranges been dropped there would be nothing for the read to collapse,
	// and every step would pass without the fix.
	got, hresp, err := client.ServicePlansAPI.GetServicePlans(ctx, id).Execute()
	if err != nil || got == nil || got.ServicePlan == nil {
		t.Fatalf("reading service plan %d back: %v %s", id, err, status(hresp))
	}

	stored := got.ServicePlan.Config
	if stored == nil || stored.Ranges == nil {
		t.Fatalf("service plan %d has no config.ranges, so the appliance is not in the state this test is about "+
			"(an all-empty config.ranges, as a save in the UI leaves)", id)
	}

	held := stored.Ranges
	for member, set := range map[string]bool{
		"minMemory": held.MinMemory.Get() != nil, "maxMemory": held.MaxMemory.Get() != nil,
		"minCores": held.MinCores.Get() != nil, "maxCores": held.MaxCores.Get() != nil,
		"minStorage": held.MinStorage.Get() != nil, "maxStorage": held.MaxStorage.Get() != nil,
	} {
		if set {
			t.Fatalf("service plan %d: config.ranges.%s has a value; want every member empty", id, member)
		}
	}

	return id
}
