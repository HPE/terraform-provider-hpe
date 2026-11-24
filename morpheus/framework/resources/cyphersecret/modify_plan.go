// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cyphersecret

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// ModifyPlan handles the write-only value: a changed value_wo (its digest
// differs from the one stored at the last write), or a value Morpheus changed
// out of band (CheckDrift), marks write_only_revision unknown, planning an
// in-place update that re-sends the configured value.
func (r *Resource) ModifyPlan(
	ctx context.Context,
	req resource.ModifyPlanRequest,
	resp *resource.ModifyPlanResponse,
) {
	wo.ModifyPlan(ctx, req, resp)
}
