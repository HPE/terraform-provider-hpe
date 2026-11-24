// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cyphersecret

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/HPE/terraform-provider-hpe/morpheus/utils/wodigest"
)

func (r *Resource) Read(
	ctx context.Context,
	req resource.ReadRequest,
	resp *resource.ReadResponse,
) {
	var state CypherSecretModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	client, err := r.NewClient(ctx)
	if err != nil {
		resp.Diagnostics.AddError("creating client failed", err.Error())

		return
	}

	key := state.Key.ValueString()

	read, found, d := readSecret(ctx, client, key)
	resp.Diagnostics.Append(d...)

	if resp.Diagnostics.HasError() {
		return
	}

	// Gone from Morpheus (deleted, or its lease expired): drop it from state
	// so the next plan recreates it. Only a plain refresh does this; a write's
	// read-back never empties the state (see Create).
	if !found {
		tflog.Info(ctx, fmt.Sprintf("cypher secret %s not found, removing from state", cypherPath(key)))
		resp.State.RemoveResource(ctx)

		return
	}

	// The value is kept in state only when the configuration manages it
	// there (value or value_json): a prior state with it set -- or, right
	// after an import by key with nothing written yet (the tracker holds its
	// import sentinel), unconditionally, so that the import carries the value.
	stored, found, d := wodigest.Load(ctx, req.Private, wo.Key())
	resp.Diagnostics.Append(d...)

	stateFromRead(&state, read, found && stored.Sentinel == wodigest.ImportSentinel)

	// Out-of-band change of a write-only value: the digest of what Morpheus
	// holds against the baseline recorded at the last write; a difference
	// makes the next plan re-send the configured value.
	drifted, driftDiags := wo.CheckDrift(ctx, resp.Private, read)
	resp.Diagnostics.Append(driftDiags...)

	if len(drifted) > 0 {
		tflog.Info(ctx, "cypher secret changed on the appliance", map[string]any{"attributes": drifted})
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
