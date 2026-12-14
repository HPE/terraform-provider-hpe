// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cyphersecret

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/HPE/terraform-provider-hpe/morpheus/utils/wodigest"
)

// Update writes the secret in place: the API's write is a create-or-update, so
// a changed value (in any of its forms; the write-only ones through their
// digests), a value Morpheus changed out of band, or a changed ttl is a single
// write of the configured value and ttl. The secret is never destroyed and
// recreated.
func (r *Resource) Update(
	ctx context.Context,
	req resource.UpdateRequest,
	resp *resource.UpdateResponse,
) {
	var plan, state, config CypherSecretModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)

	if resp.Diagnostics.HasError() {
		return
	}

	client, err := r.NewClient(ctx)
	if err != nil {
		resp.Diagnostics.AddError("creating client failed", err.Error())

		return
	}

	key := plan.Key.ValueString()

	value, err := secretValueFrom(plan, config)
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root(value.attr), "Invalid secret value", err.Error())

		return
	}

	ttl := state.Ttl.ValueInt64()
	if !plan.Ttl.IsNull() && !plan.Ttl.IsUnknown() {
		ttl = plan.Ttl.ValueInt64()
	}

	if d := writeSecret(ctx, client, key, value, ttl); d.HasError() {
		resp.Diagnostics.Append(d...)

		return
	}

	read, found, d := readSecret(ctx, client, key)
	resp.Diagnostics.Append(d...)

	if resp.Diagnostics.HasError() {
		return
	}

	if !found {
		resp.Diagnostics.AddError(
			"cypher secret written but not readable",
			fmt.Sprintf("Morpheus accepted the write of %s but answered 404 when it was read back; "+
				"run the plan again (a secret whose lease expired is recreated).", cypherPath(key)),
		)

		return
	}

	stateFromRead(&plan, read, false)

	// write_only_revision: kept, or a new one when the write-only value was
	// (re-)sent -- the plan marked it unknown.
	plan.WriteOnlyRevision = state.WriteOnlyRevision
	if wodigest.Resend(ctx, req.Plan) {
		plan.WriteOnlyRevision = wodigest.NewRevision()
	}

	// Record the configured digests and the new baseline of what Morpheus
	// holds (the value was written, so drift is re-baselined).
	resp.Diagnostics.Append(wo.StoreObserved(ctx, resp.Private, req.Config, read)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}
