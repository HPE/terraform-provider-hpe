// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cyphersecret

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// secretValue is the configured secret in whichever of its four forms: a
// string (value, value_wo) or a JSON object (value_json, value_json_wo),
// kept in the Terraform state (value, value_json) or write-only.
type secretValue struct {
	str      string
	obj      map[string]any
	isObject bool
	// inState is whether the configuration keeps the value in the state
	// (value or value_json) rather than write-only.
	inState bool
	// attr is the attribute the value came from.
	attr string
}

// secretValueFrom picks the configured form. The write-only forms are read
// from the configuration (they are never in the plan), the others from the
// plan. The configuration validator has made sure exactly one is set.
func secretValueFrom(plan, config CypherSecretModel) (secretValue, error) {
	switch {
	case isSet(config.ValueWo):
		return secretValue{str: config.ValueWo.ValueString(), attr: "value_wo"}, nil
	case isSet(config.ValueJsonWo):
		obj, err := parseObject(config.ValueJsonWo.ValueString())

		return secretValue{obj: obj, isObject: true, attr: "value_json_wo"}, err
	case isSet(plan.ValueJson.StringValue):
		obj, err := parseObject(plan.ValueJson.ValueString())

		return secretValue{obj: obj, isObject: true, inState: true, attr: "value_json"}, err
	default:
		return secretValue{str: plan.Value.ValueString(), inState: true, attr: "value"}, nil
	}
}

func isSet(v types.String) bool { return !v.IsNull() && !v.IsUnknown() }

// parseObject parses a value_json / value_json_wo string, which must be a
// JSON object: the cypher's object mode stores each field as an entry.
func parseObject(s string) (map[string]any, error) {
	var obj map[string]any

	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()

	if err := dec.Decode(&obj); err != nil {
		return nil, fmt.Errorf("not a JSON object: %w", err)
	}

	if obj == nil {
		return nil, fmt.Errorf("not a JSON object: null")
	}

	return obj, nil
}

// canonicalJSON is an object re-encoded with its keys sorted and no
// insignificant whitespace, so that two encodings of the same object compare
// equal and so that a digest of it is stable.
func canonicalJSON(obj map[string]any) string {
	b, err := json.Marshal(canonical(obj))
	if err != nil {
		return ""
	}

	return string(b)
}

// canonical returns v with every nested object's keys in sorted order and
// every number in a comparable form (encoding/json sorts map keys itself; this
// normalises json.Number against float64 so decoded and held values compare).
func canonical(v any) any {
	switch t := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}

		sort.Strings(keys)

		out := make(map[string]any, len(t))
		for _, k := range keys {
			out[k] = canonical(t[k])
		}

		return out
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = canonical(e)
		}

		return out
	case json.Number:
		if f, err := t.Float64(); err == nil {
			return f
		}

		return t.String()
	default:
		return v
	}
}

// sameObject reports whether two objects are the same value, regardless of
// key order, whitespace and number formatting.
func sameObject(a, b map[string]any) bool {
	return reflect.DeepEqual(canonical(a), canonical(b))
}

// objectState is what value_json holds in state after a read: the configured
// encoding when it is the same object as held (so key order and whitespace
// are not changes -- the type's semantic equality guards this too), otherwise
// the held object canonically encoded (so an out-of-band change shows as a
// difference).
func objectState(configured jsontypes.Normalized, held map[string]any) jsontypes.Normalized {
	if isSet(configured.StringValue) {
		if cfg, err := parseObject(configured.ValueString()); err == nil && sameObject(cfg, held) {
			return configured
		}
	}

	return jsontypes.NewNormalizedValue(canonicalJSON(held))
}
