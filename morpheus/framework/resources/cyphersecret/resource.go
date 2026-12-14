// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

// Package cyphersecret manages a secret in the Morpheus Cypher `secret/`
// mount, on the plugin framework (MORPH-21043). It replaces the SDKv2 resource
// of the same name with the same schema (id, key, value, ttl) plus a write-only
// form of the value (value_wo, with write_only_revision), and two behaviour
// changes: a value or ttl change is written in place -- the API's write is a
// create-or-update -- instead of destroying and recreating the secret, and a
// write whose read-back fails is an error naming the path rather than an
// emptied state ("Root object was present, but now absent").
package cyphersecret

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/HPE/terraform-provider-hpe/morpheus/configure"
)

// mount is the Cypher mount this resource writes to; `key` is the path below
// it. The SDKv2 resource had the same convention.
const mount = "secret/"

type Resource struct {
	configure.ResourceWithMorpheusConfigure
}

var (
	_ resource.Resource                     = &Resource{}
	_ resource.ResourceWithConfigValidators = &Resource{}
	_ resource.ResourceWithImportState      = &Resource{}
	_ resource.ResourceWithModifyPlan       = &Resource{}
)

func NewResource() resource.Resource {
	return &Resource{}
}

func (r *Resource) Metadata(
	_ context.Context,
	req resource.MetadataRequest,
	resp *resource.MetadataResponse,
) {
	resp.TypeName = req.ProviderTypeName + "_cypher_secret"
}

func (r *Resource) Schema(
	ctx context.Context,
	_ resource.SchemaRequest,
	resp *resource.SchemaResponse,
) {
	resp.Schema = CypherSecretResourceSchema(ctx)
}

// ConfigValidators: exactly one of the four value forms, and a JSON object for
// the object-mode ones.
func (r *Resource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{secretValueValidator{}}
}

// cypherPath is the API path of the secret: the mount plus the key.
func cypherPath(key string) string {
	return mount + strings.TrimPrefix(key, mount)
}

// keyFromItemKey strips the mount from the itemKey Morpheus reports.
func keyFromItemKey(itemKey string) string {
	return strings.TrimPrefix(itemKey, mount)
}

// valueAttributes are the four forms of the secret's value.
var valueAttributes = []string{"value", "value_wo", "value_json", "value_json_wo"}

// secretValueValidator requires exactly one of value, value_wo, value_json and
// value_json_wo, and that an object-mode value is a JSON object.
type secretValueValidator struct{}

func (v secretValueValidator) Description(context.Context) string {
	return "exactly one of value, value_wo, value_json and value_json_wo must be set; value_json and value_json_wo must be a JSON object"
}

func (v secretValueValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v secretValueValidator) ValidateResource(
	ctx context.Context,
	req resource.ValidateConfigRequest,
	resp *resource.ValidateConfigResponse,
) {
	var set []string

	for _, name := range valueAttributes {
		val, ok, d := configuredString(ctx, req.Config, name)
		resp.Diagnostics.Append(d...)

		if resp.Diagnostics.HasError() || !ok {
			return // unknown: validated on apply
		}

		if val == nil {
			continue
		}

		set = append(set, name)

		if strings.HasPrefix(name, "value_json") {
			if _, err := parseObject(*val); err != nil {
				resp.Diagnostics.AddAttributeError(path.Root(name), "Invalid secret value",
					fmt.Sprintf("%s must be a JSON object, for example jsonencode({ username = \"svc\" }): %s", name, err))
			}
		}
	}

	switch len(set) {
	case 0:
		resp.Diagnostics.AddAttributeError(path.Root("value_wo"), "Missing secret value",
			"one of value_wo (a string, write-only: never stored in state), value_json_wo (a JSON object, "+
				"write-only), value or value_json must be set")
	case 1:
	default:
		resp.Diagnostics.AddAttributeError(path.Root(set[1]), "Conflicting secret values",
			fmt.Sprintf("%s are the same secret in several forms; set one of them (the _wo forms keep it out of the state file)",
				strings.Join(set, " and ")))
	}
}

// configuredString reads a value attribute from the configuration: nil when
// null, ok false when unknown. value_json has the JSON custom type, which the
// framework insists is read as such.
func configuredString(ctx context.Context, cfg tfsdk.Config, name string) (*string, bool, diag.Diagnostics) {
	var sv basetypes.StringValue

	if name == "value_json" {
		var v jsontypes.Normalized

		diags := cfg.GetAttribute(ctx, path.Root(name), &v)
		sv = v.StringValue

		if diags.HasError() {
			return nil, false, diags
		}
	} else {
		var v types.String

		diags := cfg.GetAttribute(ctx, path.Root(name), &v)
		sv = v

		if diags.HasError() {
			return nil, false, diags
		}
	}

	if sv.IsUnknown() {
		return nil, false, nil
	}

	if sv.IsNull() {
		return nil, true, nil
	}

	s := sv.ValueString()

	return &s, true, nil
}
