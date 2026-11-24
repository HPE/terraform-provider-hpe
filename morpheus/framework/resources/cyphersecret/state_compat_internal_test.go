// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cyphersecret

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// State written by the SDKv2 resource (schema version 0: id string, key,
// value, ttl int) must load into the framework schema as is -- the schema is
// the same with added computed/optional attributes, which read as null
// -- so no state upgrade is needed and nothing is replaced on the first plan
// after upgrading the provider.
func TestUnitSDKv2StateLoadsUnchanged(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	sch := CypherSecretResourceSchema(ctx)

	if sch.Version != 0 {
		t.Fatalf("schema version = %d; the SDKv2 resource wrote version 0 and no upgrader exists", sch.Version)
	}

	objType := sch.Type().TerraformType(ctx).(tftypes.Object)

	// What SDKv2 wrote, with the new attributes absent (null), as Terraform
	// presents a prior state that lacks attributes the schema has.
	raw := tftypes.NewValue(objType, map[string]tftypes.Value{
		"id":                  tftypes.NewValue(tftypes.String, "27"),
		"key":                 tftypes.NewValue(tftypes.String, "trigger/gitlab_token"),
		"value":               tftypes.NewValue(tftypes.String, "glpat-first"),
		"ttl":                 tftypes.NewValue(tftypes.Number, 0),
		"value_wo":            tftypes.NewValue(tftypes.String, nil),
		"value_json":          tftypes.NewValue(tftypes.String, nil),
		"value_json_wo":       tftypes.NewValue(tftypes.String, nil),
		"write_only_revision": tftypes.NewValue(tftypes.Number, nil),
	})

	var m CypherSecretModel
	if d := (tfsdk.State{Schema: sch, Raw: raw}).Get(ctx, &m); d.HasError() {
		t.Fatalf("SDKv2 state does not load: %v", d)
	}

	if m.Id.ValueString() != "27" || m.Key.ValueString() != "trigger/gitlab_token" ||
		m.Value.ValueString() != "glpat-first" || m.Ttl.ValueInt64() != 0 || !m.ValueWo.IsNull() ||
		!m.ValueJson.IsNull() || !m.ValueJsonWo.IsNull() || !m.WriteOnlyRevision.IsNull() {
		t.Errorf("loaded model = %+v", m)
	}
}
