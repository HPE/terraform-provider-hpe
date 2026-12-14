// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

// Package actiontest is what the actions' acceptance tests share: a plan
// check for the actions a plan will invoke, and the Terraform version the
// actions need.
package actiontest

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
)

// RequireActions skips a test on a Terraform older than 1.14, the first with
// actions.
func RequireActions() tfversion.TerraformVersionCheck {
	return tfversion.SkipBelow(tfversion.Version1_14_0)
}

type expectInvocation struct {
	address string
	trigger string
}

// ExpectInvocation is a plan check that the plan invokes the action at
// address (for example "action.hpe_morpheus_cloud_refresh.sync"), and, when
// triggeredBy is not empty, that it is triggered by that resource
// (for example "hpe_morpheus_cloud.example").
func ExpectInvocation(address, triggeredBy string) plancheck.PlanCheck {
	return expectInvocation{address: address, trigger: triggeredBy}
}

func (e expectInvocation) CheckPlan(_ context.Context, req plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	if req.Plan == nil {
		resp.Error = fmt.Errorf("expected %s to be invoked: the plan is nil", e.address)

		return
	}

	var seen []string
	for _, inv := range req.Plan.ActionInvocations {
		if inv == nil {
			continue
		}

		seen = append(seen, inv.Address)
		if inv.Address != e.address {
			continue
		}

		if e.trigger != "" {
			got := ""
			if inv.LifecycleActionTrigger != nil {
				got = inv.LifecycleActionTrigger.TriggeringResourceAddress
			}

			if got != e.trigger {
				resp.Error = fmt.Errorf("expected %s to be triggered by %s, got %q", e.address, e.trigger, got)
			}
		}

		return
	}

	resp.Error = fmt.Errorf("expected %s to be invoked; the plan invokes [%s]", e.address, strings.Join(seen, ", "))
}
