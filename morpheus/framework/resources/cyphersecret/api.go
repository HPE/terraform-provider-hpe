// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cyphersecret

import (
	"context"
	"fmt"
	"net/http"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/cypherapi"
)

// writeSecret writes the secret (create or update: the API's POST is both). A
// string is sent as {"value": ...} with type=string; an object is the body
// itself with type=object, each of its fields an entry of the secret. The ttl
// is a query parameter in both cases: a number of seconds, 0 for no expiry.
func writeSecret(ctx context.Context, client *sdk.APIClient, key string, v secretValue, ttl int64) diag.Diagnostics {
	var diags diag.Diagnostics

	var body any = map[string]any{"value": v.str}

	kind := "string"

	if v.isObject {
		body, kind = v.obj, "object"
	}

	query := fmt.Sprintf("type=%s&ttl=%d", kind, ttl)

	// Decoded loosely: the response echoes the secret as data, a string or
	// an object, and only the outcome matters here.
	var out struct {
		Success *bool `json:"success"`
	}

	if _, err := cypherapi.Call(ctx, client, http.MethodPost, cypherPath(key), query, body, &out); err != nil {
		diags.AddError("write cypher secret", fmt.Sprintf("secret %s: %s", cypherPath(key), err.Error()))

		return diags
	}

	if out.Success != nil && !*out.Success {
		diags.AddError("write cypher secret", fmt.Sprintf("secret %s: Morpheus refused the write", cypherPath(key)))
	}

	return diags
}

// readSecret reads the secret. found is false on a 404.
func readSecret(ctx context.Context, client *sdk.APIClient, key string) (*sdk.GetCypherKey200Response, bool, diag.Diagnostics) {
	var diags diag.Diagnostics

	var out sdk.GetCypherKey200Response

	resp, err := cypherapi.Call(ctx, client, http.MethodGet, cypherPath(key), "", nil, &out)
	if resp != nil && resp.StatusCode == http.StatusNotFound {
		return nil, false, diags
	}

	if err != nil {
		diags.AddError("read cypher secret", fmt.Sprintf("secret %s: %s", cypherPath(key), err.Error()))

		return nil, false, diags
	}

	if out.Cypher == nil {
		diags.AddError("read cypher secret", fmt.Sprintf("secret %s: the response carried no cypher record", cypherPath(key)))

		return nil, false, diags
	}

	return &out, true, diags
}

// deleteSecret deletes the secret; a 404 is already done.
func deleteSecret(ctx context.Context, client *sdk.APIClient, key string) diag.Diagnostics {
	var diags diag.Diagnostics

	resp, err := cypherapi.Call(ctx, client, http.MethodDelete, cypherPath(key), "", nil, nil)
	if resp != nil && resp.StatusCode == http.StatusNotFound {
		return diags
	}

	if err != nil {
		diags.AddError("delete cypher secret", fmt.Sprintf("secret %s: %s", cypherPath(key), err.Error()))
	}

	return diags
}

// stateFromRead fills the model's API-backed attributes from a read: id (the
// cypher record's id, as a string -- the SDKv2 resource stored it so), ttl
// (the lease duration) and the value, in state only when the configuration
// keeps it there: value for a string secret, value_json for an object-mode
// one, each set when the prior state has it or when carry is true -- the
// resource was imported by key and nothing has been written yet, so the
// import carries the value (a write-only configuration then takes the secret
// over on its first apply). key keeps the configured form.
func stateFromRead(m *CypherSecretModel, r *sdk.GetCypherKey200Response, carry bool) {
	if r.Cypher.Id != nil {
		m.Id = types.StringValue(strconv.FormatInt(int64(*r.Cypher.Id), 10))
	}

	switch {
	case r.LeaseDuration != nil:
		m.Ttl = types.Int64Value(int64(*r.LeaseDuration))
	case r.Cypher.LeaseTimeout != nil:
		m.Ttl = types.Int64Value(*r.Cypher.LeaseTimeout)
	default:
		m.Ttl = types.Int64Value(0)
	}

	if obj, ok := heldObject(r); ok {
		if isSet(m.ValueJson.StringValue) || carry {
			m.ValueJson = objectState(m.ValueJson, obj)
		}

		m.Value = types.StringNull()

		return
	}

	if s, ok := heldString(r); ok {
		if isSet(m.Value) || carry {
			m.Value = types.StringValue(s)
		}

		m.ValueJson = jsontypes.NewNormalizedNull()
	}
}
