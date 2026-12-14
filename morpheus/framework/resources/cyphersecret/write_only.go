// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cyphersecret

import (
	"crypto/sha256"
	"encoding/hex"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/wodigest"
)

// wo tracks the write-only forms of the secret: value_wo and value_json_wo
// are sent to Morpheus but never stored in state, their changes detected
// through a private-state digest of the configured value (a change plans an
// in-place update that re-sends it). The Cypher read returns the secret
// itself, so appliance-side drift is detected too: a digest of what Morpheus
// holds is recorded after every write and compared on every refresh; a
// difference re-sends the configured value.
var wo = wodigest.Tracker{ //nolint:gosec // attribute names, not credentials
	Resource:   "cypher_secret",
	Attributes: map[string]string{"value_wo": "", "value_json_wo": ""},
	APIHash: map[string]wodigest.HashExtractor{
		"value_wo":      heldDigest,
		"value_json_wo": heldDigest,
	},
	OnDrift: wodigest.ResendPolicy,
}

// heldDigest is the APIHash extractor: a digest of the value Morpheus holds,
// from the read response, prefixed with its kind so that a secret rewritten
// from a string to an object (or back) differs too. Compared for equality
// across reads only; the secret itself is never kept. Not present when the
// response carries no data.
func heldDigest(resp any) (string, bool) {
	r, ok := resp.(*sdk.GetCypherKey200Response)
	if !ok || r == nil {
		return "", false
	}

	if obj, ok := heldObject(r); ok {
		return "object:" + sha256Hex(canonicalJSON(obj)), true
	}

	if s, ok := heldString(r); ok {
		return "string:" + sha256Hex(s), true
	}

	return "", false
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))

	return hex.EncodeToString(sum[:])
}

// heldString is the string the read response carries as data, when it does.
func heldString(r *sdk.GetCypherKey200Response) (string, bool) {
	if r == nil || r.Data == nil || r.Data.String == nil {
		return "", false
	}

	return *r.Data.String, true
}

// heldObject is the object the read response carries as data, when it does
// (an object-mode secret).
func heldObject(r *sdk.GetCypherKey200Response) (map[string]any, bool) {
	if r == nil || r.Data == nil || r.Data.MapmapOfStringAny == nil || *r.Data.MapmapOfStringAny == nil {
		return nil, false
	}

	return *r.Data.MapmapOfStringAny, true
}
