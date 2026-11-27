// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cyphersecret_test

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers/capabilities"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/cypherapi"
	"github.com/HPE/terraform-provider-hpe/provider/adapter"
)

const addr = "hpe_morpheus_cypher_secret.test"

// rejectedPath is where the configurations that are refused at plan time
// would be written; nothing is ever created under it.
const rejectedPath = "TestAccMorpheusCypherSecret"

func secretConfig(key, valueAttr, value string, ttl int) string {
	ttlLine := ""
	if ttl >= 0 {
		ttlLine = fmt.Sprintf("\n  ttl   = %d", ttl)
	}

	return testhelpers.ProviderBlock() + fmt.Sprintf(`
resource "hpe_morpheus_cypher_secret" "test" {
  key   = %q
  %s = %q%s
}
`, key, valueAttr, value, ttlLine)
}

// TestAccMorpheusCypherSecretValueInState: the in-state form. A value change
// and a ttl change are in-place updates (never a replacement), the value is
// read back, an out-of-band change shows as drift and is written back, an
// out-of-band delete recreates, and import by key works (MORPH-21043).
func TestAccMorpheusCypherSecretValueInState(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	key := acctest.RandomWithPrefix("TestAccMorpheusCypherSecret") + "/in-state"
	update := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
		plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
	}}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: secretConfig(key, "value", "first", -1),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(addr, "id"),
					resource.TestCheckResourceAttr(addr, "key", key),
					resource.TestCheckResourceAttr(addr, "value", "first"),
					resource.TestCheckResourceAttr(addr, "ttl", "0"),
					resource.TestCheckResourceAttrSet(addr, "write_only_revision"),
				),
			},
			{Config: secretConfig(key, "value", "first", -1), PlanOnly: true},
			{
				// A value change is written in place -- the customer's failing
				// case was this change as a destroy+create.
				Config:           secretConfig(key, "value", "second", -1),
				ConfigPlanChecks: update,
				Check:            resource.TestCheckResourceAttr(addr, "value", "second"),
			},
			{Config: secretConfig(key, "value", "second", -1), PlanOnly: true},
			{
				Config:           secretConfig(key, "value", "second", 86400),
				ConfigPlanChecks: update,
				Check:            resource.TestCheckResourceAttr(addr, "ttl", "86400"),
			},
			{Config: secretConfig(key, "value", "second", 86400), PlanOnly: true},
			{
				// Changed in Morpheus: drift, written back in place.
				PreConfig:        func() { writeOutOfBand(t, key, "changed-in-morpheus") },
				Config:           secretConfig(key, "value", "second", 86400),
				ConfigPlanChecks: update,
				Check:            resource.TestCheckResourceAttr(addr, "value", "second"),
			},
			{
				// Deleted in Morpheus: recreated.
				PreConfig: func() { deleteOutOfBand(t, key) },
				Config:    secretConfig(key, "value", "second", 86400),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionCreate),
				}},
				Check: resource.TestCheckResourceAttr(addr, "value", "second"),
			},
			{
				ResourceName:  addr,
				ImportState:   true,
				ImportStateId: key,
				// Import by key carries the value into state.
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"write_only_revision"},
			},
		},
	})
}

// TestAccMorpheusCypherSecretWriteOnly: the write-only form. The value is
// sent on create and whenever its digest changes; a ttl-only change writes the
// (unchanged) value too, since Cypher's write is whole; an out-of-band change
// of the value is detected from what Morpheus holds and written back; the
// import forms work.
func TestAccMorpheusCypherSecretWriteOnly(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	key := acctest.RandomWithPrefix("TestAccMorpheusCypherSecret") + "/write-only"
	rec := testhelpers.RecordRequests(t) // not parallel: process-wide

	c := testhelpers.WriteOnlyCase{ //nolint:gosec // attribute names, not credentials
		Address:   addr,
		Attribute: "value_wo",
		APIPath:   "/api/cypher/secret/",
		APIKey:    "value",
		Config: func(value, _ string, unrelated bool) string {
			ttl := -1
			if unrelated {
				ttl = 3600
			}

			return secretConfig(key, "value_wo", value, ttl)
		},
		ImportIDFunc: func(*terraform.State) (string, error) { return key, nil },
	}

	update := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
		plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
	}}

	steps := []resource.TestStep{
		{
			PreConfig: rec.Reset,
			Config:    c.Config("Secret123!", "", false),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckNoResourceAttr(addr, "value"),
				resource.TestCheckResourceAttrSet(addr, "write_only_revision"),
				rec.ExpectSent(c.APIPath, c.APIKey, true),
				heldValueIs(t, key, "Secret123!"),
			),
		},
		{Config: c.Config("Secret123!", "", false), PlanOnly: true},
		{
			PreConfig:        rec.Reset,
			Config:           c.Config("Secret456!", "", false),
			ConfigPlanChecks: update,
			Check: resource.ComposeAggregateTestCheckFunc(
				rec.ExpectSent(c.APIPath, c.APIKey, true),
				heldValueIs(t, key, "Secret456!"),
			),
		},
		{Config: c.Config("Secret456!", "", false), PlanOnly: true},
		{
			// ttl only: an update that writes the secret whole.
			PreConfig:        rec.Reset,
			Config:           c.Config("Secret456!", "", true),
			ConfigPlanChecks: update,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(addr, "ttl", "3600"),
				heldValueIs(t, key, "Secret456!"),
			),
		},
		{Config: c.Config("Secret456!", "", true), PlanOnly: true},
		{
			// Changed in Morpheus: detected from the held value, written back.
			PreConfig:        func() { writeOutOfBand(t, key, "changed-in-morpheus") },
			Config:           c.Config("Secret456!", "", true),
			ConfigPlanChecks: update,
			Check:            heldValueIs(t, key, "Secret456!"),
		},
		{Config: c.Config("Secret456!", "", true), PlanOnly: true},
	}
	// An import by key alone carries the value into state (the digest form
	// does not), so that attribute is ignored by the import verification.
	steps = append(steps, testhelpers.WriteOnlyImportSteps(c, "Secret456!", "value")...)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps:                    steps,
	})
}

// TestAccMorpheusCypherSecretOneValue: exactly one of value and value_wo.
func TestAccMorpheusCypherSecretOneValue(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: testhelpers.ProviderBlock() + fmt.Sprintf(`
resource "hpe_morpheus_cypher_secret" "test" {
  key = %q
}
`, rejectedPath+"/none"),
				ExpectError: regexp.MustCompile(`Missing secret value`),
			},
			{
				Config: testhelpers.ProviderBlock() + fmt.Sprintf(`
resource "hpe_morpheus_cypher_secret" "test" {
  key      = %q
  value    = "a"
  value_wo = "b"
}
`, rejectedPath+"/both"),
				ExpectError: regexp.MustCompile(`Conflicting secret values`),
			},
			{
				Config: testhelpers.ProviderBlock() + fmt.Sprintf(`
resource "hpe_morpheus_cypher_secret" "test" {
  key        = %q
  value      = "a"
  value_json = jsonencode({ a = 1 })
}
`, rejectedPath+"/both-kinds"),
				ExpectError: regexp.MustCompile(`Conflicting secret values`),
			},
			{
				Config: testhelpers.ProviderBlock() + fmt.Sprintf(`
resource "hpe_morpheus_cypher_secret" "test" {
  key           = %q
  value_json_wo = jsonencode(["a"])
}
`, rejectedPath+"/not-an-object"),
				ExpectError: regexp.MustCompile(`must be a JSON object`),
			},
		},
	})
}

// TestAccMorpheusCypherSecretObject: object mode (value_json, value_json_wo).
// The object is written as the body with type=object and read back; the same
// object encoded in another key order is not a change; a field changed in
// Morpheus is drift, written back in place; a changed field is an in-place
// update; an import by key carries the object into value_json; the write-only
// form is sent and never stored, its drift detected from what Morpheus holds,
// and its import forms work (MORPH-21127).
func TestAccMorpheusCypherSecretObject(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	key := acctest.RandomWithPrefix("TestAccMorpheusCypherSecret") + "/object"

	cfg := func(attr, valueJSON string) string {
		return testhelpers.ProviderBlock() + fmt.Sprintf(`
resource "hpe_morpheus_cypher_secret" "test" {
  key = %q
  %s  = %s
}
`, key, attr, valueJSON)
	}

	update := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
		plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
	}}

	const (
		v1 = `{"password":"p4ss","port":8443,"username":"svc"}`
		v2 = `{"password":"n3w","port":8443,"username":"svc"}`
		w1 = `{"password":"w0","port":8443,"username":"svc"}`
	)

	var firstID string

	c := testhelpers.WriteOnlyCase{ //nolint:gosec // attribute names, not credentials
		Address:   addr,
		Attribute: "value_json_wo",
		APIPath:   "/api/cypher/secret/",
		APIKey:    "username", // the object is the body
		Config: func(value, _ string, _ bool) string {
			return cfg("value_json_wo", fmt.Sprintf("%q", value))
		},
		ImportIDFunc: func(*terraform.State) (string, error) { return key, nil },
	}

	steps := []resource.TestStep{
		{
			Config: cfg("value_json", `jsonencode({ username = "svc", password = "p4ss", port = 8443 })`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(addr, "value_json", v1), // jsonencode sorts keys
				resource.TestCheckNoResourceAttr(addr, "value"),
				resource.TestCheckResourceAttr(addr, "ttl", "0"),
				resource.TestCheckResourceAttrWith(addr, "id", func(v string) error {
					firstID = v

					return nil
				}),
				heldObjectIs(t, key, "username", "svc"),
			),
		},
		{
			// Same object, keys in another order and spaced: no change.
			Config:   cfg("value_json", `"{\"port\": 8443, \"password\": \"p4ss\", \"username\": \"svc\"}"`),
			PlanOnly: true,
		},
		{
			// A field changed in Morpheus: drift, written back in place.
			PreConfig: func() {
				writeObjectOutOfBand(t, key, map[string]any{"username": "svc", "password": "changed-in-morpheus", "port": 8443})
			},
			Config:           cfg("value_json", `jsonencode({ username = "svc", password = "p4ss", port = 8443 })`),
			ConfigPlanChecks: update,
			Check:            heldObjectIs(t, key, "password", "p4ss"),
		},
		{
			// A changed field: an in-place update of the same secret.
			Config:           cfg("value_json", `jsonencode({ username = "svc", password = "n3w", port = 8443 })`),
			ConfigPlanChecks: update,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(addr, "value_json", v2),
				resource.TestCheckResourceAttrWith(addr, "id", func(v string) error {
					if v != firstID {
						return fmt.Errorf("id changed from %s to %s: the secret was recreated", firstID, v)
					}

					return nil
				}),
				heldObjectIs(t, key, "password", "n3w"),
			),
		},
		{
			// Import by key carries the stored object into value_json.
			ResourceName:            addr,
			ImportState:             true,
			ImportStateId:           key,
			ImportStateVerify:       true,
			ImportStateVerifyIgnore: []string{"write_only_revision"},
		},
		{
			// The write-only form: sent, never stored; the in-state form cleared.
			Config:           c.Config(w1, "", false),
			ConfigPlanChecks: update,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckNoResourceAttr(addr, "value_json"),
				resource.TestCheckNoResourceAttr(addr, "value_json_wo"),
				heldObjectIs(t, key, "password", "w0"),
			),
		},
		{Config: c.Config(w1, "", false), PlanOnly: true},
		{
			// Drift of a write-only object: detected from what Morpheus holds, written back.
			PreConfig: func() {
				writeObjectOutOfBand(t, key, map[string]any{"username": "svc", "password": "changed-in-morpheus", "port": 8443})
			},
			Config:           c.Config(w1, "", false),
			ConfigPlanChecks: update,
			Check:            heldObjectIs(t, key, "password", "w0"),
		},
		{Config: c.Config(w1, "", false), PlanOnly: true},
	}
	steps = append(steps, testhelpers.WriteOnlyImportSteps(c, w1, "value_json")...)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps:                    steps,
	})
}

func apiClient(t *testing.T) *sdk.APIClient {
	t.Helper()

	client, err := testhelpers.NewClientForServer(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}

	return client
}

// writeOutOfBand changes the secret behind Terraform's back.
func writeOutOfBand(t *testing.T, key, value string) {
	t.Helper()

	_, err := cypherapi.Call(context.Background(), apiClient(t), http.MethodPost, "secret/"+key, "type=string",
		map[string]any{"value": value}, nil)
	if err != nil {
		t.Fatalf("out-of-band write of %s: %v", key, err)
	}
}

func deleteOutOfBand(t *testing.T, key string) {
	t.Helper()

	if _, err := cypherapi.Call(context.Background(), apiClient(t), http.MethodDelete, "secret/"+key, "", nil, nil); err != nil {
		t.Fatalf("out-of-band delete of %s: %v", key, err)
	}
}

// heldValueIs checks what Morpheus holds for the key.
func heldValueIs(t *testing.T, key, want string) resource.TestCheckFunc {
	t.Helper()

	return func(*terraform.State) error {
		var read sdk.GetCypherKey200Response
		if _, err := cypherapi.Call(context.Background(), apiClient(t), http.MethodGet, "secret/"+key, "", nil, &read); err != nil {
			return fmt.Errorf("read %s: %w", key, err)
		}

		if read.Data == nil || read.Data.String == nil {
			return fmt.Errorf("read %s: no string data", key)
		}

		if *read.Data.String != want {
			return fmt.Errorf("Morpheus holds %q for %s, want %q", *read.Data.String, key, want)
		}

		return nil
	}
}

// writeObjectOutOfBand rewrites the secret as an object behind Terraform's back.
func writeObjectOutOfBand(t *testing.T, key string, obj map[string]any) {
	t.Helper()

	_, err := cypherapi.Call(context.Background(), apiClient(t), http.MethodPost, "secret/"+key, "type=object&ttl=0", obj, nil)
	if err != nil {
		t.Fatalf("out-of-band object write of %s: %v", key, err)
	}
}

// heldObjectIs checks a field of the object Morpheus holds for the key.
func heldObjectIs(t *testing.T, key, field, want string) resource.TestCheckFunc {
	t.Helper()

	return func(*terraform.State) error {
		var read sdk.GetCypherKey200Response
		if _, err := cypherapi.Call(context.Background(), apiClient(t), http.MethodGet, "secret/"+key, "", nil, &read); err != nil {
			return fmt.Errorf("read %s: %w", key, err)
		}

		if read.Data == nil || read.Data.MapmapOfStringAny == nil {
			return fmt.Errorf("read %s: no object data", key)
		}

		if got := fmt.Sprint((*read.Data.MapmapOfStringAny)[field]); got != want {
			return fmt.Errorf("Morpheus holds %s=%q for %s, want %q", field, got, key, want)
		}

		return nil
	}
}
