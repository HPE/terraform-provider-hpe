// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cyphersecret_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	fwprovider "github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/HPE/terraform-provider-hpe/morpheus"
	"github.com/HPE/terraform-provider-hpe/morpheus/model"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/clientfactory"
	"github.com/HPE/terraform-provider-hpe/provider/adapter"
)

// fakeCypher is an in-memory Cypher secret/ mount: POST writes (create or
// update), GET reads, DELETE removes. vanishAfterWrite makes every GET after
// a write answer 404, which is what the customer's appliance did (MORPH-21043):
// the SDKv2 resource then emptied its state and Terraform reported "Root
// object was present, but now absent".
type fakeCypher struct {
	mu               sync.Mutex
	secrets          map[string]fakeSecret
	nextID           int
	vanishAfterWrite bool
	log              []string
}

type fakeSecret struct {
	id    int
	value string         // string mode
	obj   map[string]any // object mode (type=object): the body is the object
	ttl   int64
}

func newFakeCypher() *fakeCypher {
	return &fakeCypher{secrets: map[string]fakeSecret{}, nextID: 1}
}

func (f *fakeCypher) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()

		f.log = append(f.log, r.Method+" "+r.URL.Path)

		if r.URL.Path == "/api/whoami" {
			writeJSON(w, 200, map[string]any{"user": map[string]any{"id": 1, "username": "fake"}})

			return
		}

		path := strings.TrimPrefix(r.URL.Path, "/api/cypher/")
		if path == r.URL.Path {
			http.NotFound(w, r)

			return
		}

		switch r.Method {
		case http.MethodPost:
			body, _ := io.ReadAll(r.Body)

			s, ok := f.secrets[path]
			if !ok {
				s = fakeSecret{id: f.nextID}
				f.nextID++
			}

			if ttl := r.URL.Query().Get("ttl"); ttl != "" {
				fmt.Sscanf(ttl, "%d", &s.ttl)
			}

			if r.URL.Query().Get("type") == "object" {
				var obj map[string]any

				_ = json.Unmarshal(body, &obj)
				s.obj, s.value = obj, ""
			} else {
				var in struct {
					Value string `json:"value"`
				}

				_ = json.Unmarshal(body, &in)
				s.value, s.obj = in.Value, nil
			}

			f.secrets[path] = s

			if f.vanishAfterWrite {
				delete(f.secrets, path)
			}

			// The appliance echoes the secret: a string, or the object itself.
			var echoed any = s.value
			if s.obj != nil {
				echoed = s.obj
			}

			writeJSON(w, 200, map[string]any{
				"success": true, "data": echoed,
				"cypher": map[string]any{"id": s.id, "itemKey": path, "leaseTimeout": s.ttl},
			})
		case http.MethodGet:
			s, ok := f.secrets[path]
			if !ok {
				writeJSON(w, 404, map[string]any{"success": false, "msg": "not found"})

				return
			}

			var data any = s.value

			kind := "string"

			if s.obj != nil {
				data, kind = s.obj, "object"
			}

			writeJSON(w, 200, map[string]any{
				"success": true, "data": data, "type": kind, "lease_duration": s.ttl,
				"cypher": map[string]any{"id": s.id, "itemKey": path, "leaseTimeout": s.ttl},
			})
		case http.MethodDelete:
			if _, ok := f.secrets[path]; !ok {
				writeJSON(w, 404, map[string]any{"success": false})

				return
			}

			delete(f.secrets, path)
			writeJSON(w, 200, map[string]any{"success": true})
		default:
			http.Error(w, "method", http.StatusMethodNotAllowed)
		}
	})
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

func fakeProviderConfig(url string) string {
	return fmt.Sprintf(`
provider "hpe" {
  morpheus {
    url          = %q
    access_token = "fake-token"
    insecure     = true
  }
}
`, url)
}

func newTestProvider() fwprovider.Provider {
	inner := &morpheus.MorpheusProvider{
		NewClientFactory: func(m model.MorpheusProviderModel) *clientfactory.ClientFactory {
			return clientfactory.New(m)
		},
	}

	return adapter.NewAdaptedProvider(inner)
}

// TestUnitCypherSecretWriteThenNotReadable: the customer's failure mode. The
// write is accepted and the read-back answers 404. The apply fails with an
// error that names the path and says what to do; the state is not emptied
// (no "Root object was present, but now absent"), and the raw path keeps its
// slashes (no %2F, which the appliance rejects).
func TestUnitCypherSecretWriteThenNotReadable(t *testing.T) {
	t.Parallel()

	fake := newFakeCypher()
	fake.vanishAfterWrite = true
	srv := httptest.NewServer(fake.handler())
	defer srv.Close()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, newTestProvider(), nil),
		Steps: []resource.TestStep{
			{
				Config: fakeProviderConfig(srv.URL) + `
resource "hpe_morpheus_cypher_secret" "s" {
  key      = "trigger/gitlab_token"
  value_wo = "glpat-first"
}
`,
				ExpectError: regexp.MustCompile(`(?s)written but not readable.*secret/trigger/gitlab_token.*404`),
			},
		},
	})

	fake.mu.Lock()
	defer fake.mu.Unlock()

	for _, l := range fake.log {
		if strings.Contains(l, "%2F") {
			t.Errorf("a cypher path was sent escaped: %s", l)
		}
	}

	if !strings.Contains(strings.Join(fake.log, "\n"), "POST /api/cypher/secret/trigger/gitlab_token") {
		t.Errorf("the write did not reach POST /api/cypher/secret/trigger/gitlab_token: %v", fake.log)
	}
}

// TestUnitCypherSecretLifecycleOnFake: against the fake, a value change is an
// in-place update that writes the whole secret; a value changed behind
// Terraform's back is re-written; a deleted secret is recreated.
func TestUnitCypherSecretLifecycleOnFake(t *testing.T) {
	t.Parallel()

	fake := newFakeCypher()
	srv := httptest.NewServer(fake.handler())
	defer srv.Close()

	cfg := func(value string) string {
		return fakeProviderConfig(srv.URL) + fmt.Sprintf(`
resource "hpe_morpheus_cypher_secret" "s" {
  key      = "trigger/gitlab_token"
  value_wo = %q
}
`, value)
	}

	const addr = "hpe_morpheus_cypher_secret.s"

	update := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
		plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
	}}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, newTestProvider(), nil),
		Steps: []resource.TestStep{
			{
				Config: cfg("glpat-first"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", "1"),
					resource.TestCheckResourceAttr(addr, "ttl", "0"),
					fakeHolds(fake, "secret/trigger/gitlab_token", "glpat-first"),
				),
			},
			{Config: cfg("glpat-first"), PlanOnly: true},
			{
				Config:           cfg("glpat-second"),
				ConfigPlanChecks: update,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", "1"), // the same secret, written in place
					fakeHolds(fake, "secret/trigger/gitlab_token", "glpat-second"),
				),
			},
			{
				PreConfig: func() {
					fake.mu.Lock()
					s := fake.secrets["secret/trigger/gitlab_token"]
					s.value = "changed-elsewhere"
					fake.secrets["secret/trigger/gitlab_token"] = s
					fake.mu.Unlock()
				},
				Config:           cfg("glpat-second"),
				ConfigPlanChecks: update,
				Check:            fakeHolds(fake, "secret/trigger/gitlab_token", "glpat-second"),
			},
			{
				PreConfig: func() {
					fake.mu.Lock()
					delete(fake.secrets, "secret/trigger/gitlab_token")
					fake.mu.Unlock()
				},
				Config: cfg("glpat-second"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionCreate),
				}},
				Check: fakeHolds(fake, "secret/trigger/gitlab_token", "glpat-second"),
			},
		},
	})
}

func fakeHolds(f *fakeCypher, path, want string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()

		s, ok := f.secrets[path]
		if !ok {
			return fmt.Errorf("fake holds no %s", path)
		}

		if s.value != want {
			return fmt.Errorf("fake holds %q for %s, want %q", s.value, path, want)
		}

		return nil
	}
}

// TestUnitCypherSecretObjectOnFake: object mode on the fake. value_json is
// written as the object (type=object) and read back; the same object encoded
// in another key order is not a change; an out-of-band change of a field is
// drift, written back in place; the value_json_wo form is sent and never
// stored; an import by key carries the object into value_json.
func TestUnitCypherSecretObjectOnFake(t *testing.T) {
	t.Parallel()

	fake := newFakeCypher()
	srv := httptest.NewServer(fake.handler())
	defer srv.Close()

	const (
		addr    = "hpe_morpheus_cypher_secret.o"
		path    = "secret/creds/svc"
		ordered = `{"password":"p4ss","port":8443,"username":"svc"}`
	)

	cfg := func(attr, valueJSON string) string {
		return fakeProviderConfig(srv.URL) + fmt.Sprintf(`
resource "hpe_morpheus_cypher_secret" "o" {
  key = "creds/svc"
  %s  = %s
}
`, attr, valueJSON)
	}

	update := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
		plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
	}}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, newTestProvider(), nil),
		Steps: []resource.TestStep{
			{
				// Not an object: rejected at plan time.
				Config:      cfg("value_json", `jsonencode(["a", "b"])`),
				ExpectError: regexp.MustCompile(`must be a JSON object`),
			},
			{
				Config: cfg("value_json", `jsonencode({ username = "svc", password = "p4ss", port = 8443 })`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "value_json", ordered), // jsonencode sorts keys
					resource.TestCheckNoResourceAttr(addr, "value"),
					fakeHoldsObject(fake, path, "username", "svc"),
				),
			},
			{
				// Same object, keys in another order and spaced: no change.
				Config:   cfg("value_json", `"{\"port\": 8443, \"password\": \"p4ss\", \"username\": \"svc\"}"`),
				PlanOnly: true,
			},
			{
				// Changed in Morpheus: drift, written back in place.
				PreConfig: func() {
					fake.mu.Lock()
					fake.secrets[path].obj["password"] = "changed-elsewhere"
					fake.mu.Unlock()
				},
				Config:           cfg("value_json", `jsonencode({ username = "svc", password = "p4ss", port = 8443 })`),
				ConfigPlanChecks: update,
				Check:            fakeHoldsObject(fake, path, "password", "p4ss"),
			},
			{
				// A changed field: an in-place update of the same secret.
				Config:           cfg("value_json", `jsonencode({ username = "svc", password = "n3w", port = 8443 })`),
				ConfigPlanChecks: update,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", "1"),
					fakeHoldsObject(fake, path, "password", "n3w"),
				),
			},
			{
				// Import by key carries the stored object into value_json.
				ResourceName:            addr,
				ImportState:             true,
				ImportStateId:           "creds/svc",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"write_only_revision"},
			},
			{
				// The write-only form: sent, never stored; the in-state form cleared.
				Config:           cfg("value_json_wo", `jsonencode({ username = "svc", password = "w0", port = 8443 })`),
				ConfigPlanChecks: update,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(addr, "value_json"),
					resource.TestCheckNoResourceAttr(addr, "value_json_wo"),
					fakeHoldsObject(fake, path, "password", "w0"),
				),
			},
			{Config: cfg("value_json_wo", `jsonencode({ username = "svc", password = "w0", port = 8443 })`), PlanOnly: true},
			{
				// Drift of a write-only object: detected from what Morpheus holds, written back.
				PreConfig: func() {
					fake.mu.Lock()
					fake.secrets[path].obj["password"] = "changed-elsewhere"
					fake.mu.Unlock()
				},
				Config:           cfg("value_json_wo", `jsonencode({ username = "svc", password = "w0", port = 8443 })`),
				ConfigPlanChecks: update,
				Check:            fakeHoldsObject(fake, path, "password", "w0"),
			},
		},
	})
}

// TestUnitCypherSecretImportCarriesValue: an import by key reads the string
// value into state (the SDKv2 resource did so too), so a configuration that
// keeps it in state plans no change; a write-only configuration takes the
// secret over with one write.
func TestUnitCypherSecretImportCarriesValue(t *testing.T) {
	t.Parallel()

	fake := newFakeCypher()
	srv := httptest.NewServer(fake.handler())
	defer srv.Close()

	fake.secrets["secret/imported"] = fakeSecret{id: 7, value: "pre-existing"}

	const addr = "hpe_morpheus_cypher_secret.i"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, newTestProvider(), nil),
		Steps: []resource.TestStep{
			{
				Config: fakeProviderConfig(srv.URL) + `
resource "hpe_morpheus_cypher_secret" "i" {
  key   = "imported"
  value = "pre-existing"
}
`,
				ResourceName:       addr,
				ImportState:        true,
				ImportStateId:      "imported",
				ImportStatePersist: true,
				ImportStateCheck: func(s []*terraform.InstanceState) error {
					if got := s[0].Attributes["value"]; got != "pre-existing" {
						return fmt.Errorf("value after import = %q, want the stored value", got)
					}

					if got := s[0].Attributes["id"]; got != "7" {
						return fmt.Errorf("id after import = %q, want 7", got)
					}

					return nil
				},
			},
			{
				// The in-state configuration matches what was imported: no change.
				Config: fakeProviderConfig(srv.URL) + `
resource "hpe_morpheus_cypher_secret" "i" {
  key   = "imported"
  value = "pre-existing"
}
`,
				PlanOnly: true,
			},
			{
				// A write-only configuration takes it over: one write, value leaves the state.
				Config: fakeProviderConfig(srv.URL) + `
resource "hpe_morpheus_cypher_secret" "i" {
  key      = "imported"
  value_wo = "taken-over"
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(addr, "value"),
					fakeHolds(fake, "secret/imported", "taken-over"),
				),
			},
			{
				Config: fakeProviderConfig(srv.URL) + `
resource "hpe_morpheus_cypher_secret" "i" {
  key      = "imported"
  value_wo = "taken-over"
}
`,
				PlanOnly: true,
			},
		},
	})
}

func fakeHoldsObject(f *fakeCypher, path, field, want string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()

		s, ok := f.secrets[path]
		if !ok || s.obj == nil {
			return fmt.Errorf("fake holds no object at %s", path)
		}

		if got := fmt.Sprint(s.obj[field]); got != want {
			return fmt.Errorf("fake holds %s=%q for %s, want %q", field, got, path, want)
		}

		return nil
	}
}
