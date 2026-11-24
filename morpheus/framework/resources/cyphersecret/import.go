// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cyphersecret

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// ImportState imports a secret by its key (the path below the `secret/`
// mount, as in the configuration), optionally with the sha256 digest of the
// configured write-only value: "<key>#value_wo=<sha256 hex>" (see wodigest).
// The id and ttl are read on the first refresh; the value is read into state
// only if the configuration then manages it with `value`.
func (r *Resource) ImportState(
	ctx context.Context,
	req resource.ImportStateRequest,
	resp *resource.ImportStateResponse,
) {
	key, ok := wo.Import(ctx, req, resp)
	if !ok {
		return
	}

	key = keyFromItemKey(key)
	if key == "" {
		resp.Diagnostics.AddError("import cypher_secret", "the import ID is the secret's key (its path below secret/), which must not be empty")

		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("key"), types.StringValue(key))...)
	// id is read on the refresh; a placeholder keeps the state well-formed.
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), types.StringValue(key))...)
}
