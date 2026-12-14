// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cyphersecret

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/HPE/terraform-provider-hpe/morpheus/utils/wodigest"
)

func (r *Resource) Create(
	ctx context.Context,
	req resource.CreateRequest,
	resp *resource.CreateResponse,
) {
	var plan, config CypherSecretModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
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

	ttl := int64(0)
	if !plan.Ttl.IsNull() && !plan.Ttl.IsUnknown() {
		ttl = plan.Ttl.ValueInt64()
	}

	if d := writeSecret(ctx, client, key, value, ttl); d.HasError() {
		resp.Diagnostics.Append(d...)

		return
	}

	// The write was accepted; what Morpheus holds is the state. A secret that
	// cannot be read back right after its write is an error that names the
	// path -- not an emptied state, which Terraform reports as "Root object
	// was present, but now absent" and leaves nothing to destroy by.
	read, found, d := readSecret(ctx, client, key)
	resp.Diagnostics.Append(d...)

	if resp.Diagnostics.HasError() {
		return
	}

	if !found {
		resp.Diagnostics.AddError(
			"cypher secret written but not readable",
			fmt.Sprintf("Morpheus accepted the write of %s but answered 404 when it was read back. "+
				"The secret may have expired at once (a ttl in the past?) or the mount may not store "+
				"it under that path; check it in the Morpheus UI (Tools > Cypher) and import it with "+
				"`terraform import ... %q` once it is readable.", cypherPath(key), key),
		)

		return
	}

	stateFromRead(&plan, read, false)
	plan.WriteOnlyRevision = wodigest.NewRevision()

	// The digests of the configured write-only value, and the baseline of
	// what Morpheus holds, for change and drift detection.
	resp.Diagnostics.Append(wo.Store(ctx, resp.Private, req.Config)...)
	resp.Diagnostics.Append(wo.Observe(ctx, resp.Private, read)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}
