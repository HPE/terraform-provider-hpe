// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package morpheus

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/action"

	"github.com/HPE/terraform-provider-hpe/morpheus/framework/actions/cloudrefresh"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/actions/integrationrefresh"
)

// Actions are the provider's Terraform actions (Terraform 1.14 or later):
// imperative operations on the appliance that own no object, so they are
// not resources.
func (p *MorpheusProvider) Actions(_ context.Context) []func() action.Action {
	return []func() action.Action{
		cloudrefresh.NewAction,
		integrationrefresh.NewAction,
	}
}
