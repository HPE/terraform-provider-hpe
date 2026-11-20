// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/wodigest"
)

func externalValue(apiURL, token, access string) ConfigExternalKubernetesValue {
	attrs := map[string]attr.Value{
		"api_url":           basetypes.NewStringValue(apiURL),
		"api_token_wo":      basetypes.NewStringNull(),
		"service_access_wo": basetypes.NewStringNull(),
	}

	if token != "" {
		attrs["api_token_wo"] = basetypes.NewStringValue(token)
	}

	if access != "" {
		attrs["service_access_wo"] = basetypes.NewStringValue(access)
	}

	return NewConfigExternalKubernetesValueMust(
		ConfigExternalKubernetesValue{}.AttributeTypes(context.Background()), attrs)
}

// TestUnitExternalKubernetesConfig: the server.config payload carries apiUrl
// from the plan and the write-only credentials from the configuration, and
// omits a credential that is not set rather than sending it empty.
func TestUnitExternalKubernetesConfig(t *testing.T) {
	t.Parallel()

	// The plan never carries write-only values; the config does.
	plan := externalValue("https://10.0.0.5:6443", "", "")
	config := externalValue("https://10.0.0.5:6443", "tok", "kubeconfig")

	got := externalKubernetesConfig(plan, config)

	want := map[string]any{"apiUrl": "https://10.0.0.5:6443", "apiToken": "tok", "serviceAccess": "kubeconfig"}
	if len(got) != len(want) {
		t.Fatalf("config = %v, want %v", got, want)
	}

	for k, v := range want {
		if got[k] != v {
			t.Errorf("config[%q] = %v, want %v", k, got[k], v)
		}
	}

	tokenOnly := externalKubernetesConfig(plan, externalValue("https://10.0.0.5:6443", "tok", ""))
	if _, has := tokenOnly["serviceAccess"]; has {
		t.Errorf("unset service_access_wo must be omitted, got %v", tokenOnly)
	}

	if tokenOnly["apiToken"] != "tok" {
		t.Errorf("apiToken = %v, want tok", tokenOnly["apiToken"])
	}
}

// TestUnitExternalKubernetesDeleteParams: only an external Kubernetes cluster
// asks Morpheus to leave its resources alone; every cluster is force-deleted.
func TestUnitExternalKubernetesDeleteParams(t *testing.T) {
	t.Parallel()

	force, remove, set := externalKubernetesDeleteParams(clusterTypeCodeExternalKubernetes)
	if force != "on" || remove != "off" || !set {
		t.Errorf("external: got force=%q removeResources=%q set=%v, want on/off/true", force, remove, set)
	}

	for _, code := range []string{clusterTypeCodeMVM, clusterTypeCodeKubernetes, ""} {
		force, _, set := externalKubernetesDeleteParams(code)
		if force != "on" || set {
			t.Errorf("%q: got force=%q set=%v, want on/false", code, force, set)
		}
	}
}

// TestUnitExternalKubernetesDeleteQuery drives applyDeleteParams through the
// real SDK request against a fake appliance and pins the query string Morpheus
// receives for each cluster type.
func TestUnitExternalKubernetesDeleteQuery(t *testing.T) {
	t.Parallel()

	var got []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || !strings.HasPrefix(r.URL.Path, "/api/clusters/") {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}

		got = append(got, r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"success":true}`)
	}))
	defer srv.Close()

	cfg := sdk.NewConfiguration()
	cfg.Servers = sdk.ServerConfigurations{{URL: srv.URL}}
	client := sdk.NewAPIClient(cfg)
	ctx := context.Background()

	for _, code := range []string{clusterTypeCodeExternalKubernetes, clusterTypeCodeMVM} {
		req := applyDeleteParams(client.ClustersAPI.DeleteCluster(ctx, 5), ClusterModel{
			ClusterTypeCode:          basetypes.NewStringValue(code),
			ConfigExternalKubernetes: NewConfigExternalKubernetesValueNull(),
		})
		if _, _, err := req.Execute(); err != nil {
			t.Fatalf("%s: DELETE: %v", code, err)
		}
	}

	for _, code := range []string{"", clusterTypeCodeMVM} {
		req := applyDeleteParams(client.ClustersAPI.DeleteCluster(ctx, 5), ClusterModel{
			ClusterTypeCode:          basetypes.NewStringValue(code),
			ConfigExternalKubernetes: externalValue("https://u", "", ""),
		})
		if _, _, err := req.Execute(); err != nil {
			t.Fatal(err)
		}
	}

	if len(got) != 4 {
		t.Fatalf("expected 4 requests, got %d", len(got))
	}
	for _, query := range got[2:] {
		if !strings.Contains(query, "removeResources=off") {
			t.Errorf("typed external delete query = %q, want removeResources=off", query)
		}
	}

	if !strings.Contains(got[0], "force=on") || !strings.Contains(got[0], "removeResources=off") {
		t.Errorf("external delete query = %q, want force=on and removeResources=off", got[0])
	}

	if !strings.Contains(got[1], "force=on") || strings.Contains(got[1], "removeResources") {
		t.Errorf("hvm delete query = %q, want force=on without removeResources", got[1])
	}
}

// TestUnitDecideExternalLayout: the gate refuses a non-external layout, allows
// an external one, and fails open when the provision type is unknown.
func TestUnitDecideExternalLayout(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	if refuse, _ := decideExternalLayout(ctx, 1, strptr("external")); refuse {
		t.Error("external layout refused")
	}

	for _, code := range []*string{nil, strptr("")} {
		if refuse, _ := decideExternalLayout(ctx, 1, code); refuse {
			t.Errorf("unknown provision type %v refused, want fail-open", code)
		}
	}

	refuse, detail := decideExternalLayout(ctx, 157, strptr("mvm"))
	if !refuse {
		t.Fatal("mvm layout allowed, want refuse")
	}

	if !strings.Contains(detail, "157") || !strings.Contains(detail, `"mvm"`) || !strings.Contains(detail, `"external"`) {
		t.Errorf("detail %q does not name the layout, its provision type and the required one", detail)
	}
}

// TestUnitExternalKubernetesDrift: the credentials echoed back by the cluster
// GET seed the baseline; a rotated token is reported as drift on the token
// attribute only, and a GET without the fields teaches nothing.
func TestUnitExternalKubernetesDrift(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	private := newMapPrivate()

	seed := wodigest.Compute(wodigest.Attrs{
		externalKubernetesTokenAttr:  "d1",
		externalKubernetesAccessAttr: "d2",
	}, wo.Immutable)
	if d := wodigest.Store(ctx, private, wo.Key(), seed); d.HasError() {
		t.Fatalf("seed: %v", d)
	}

	base := newExternalKubernetesDigest(map[string]any{"apiUrl": "u", "apiToken": "tok", "serviceAccess": "kc"})
	if !base.tokenPresent || !base.accessPresent {
		t.Fatal("digest of a config with credentials must be present")
	}

	sum := sha256.Sum256([]byte("tok"))
	if base.token != hex.EncodeToString(sum[:]) {
		t.Errorf("token digest = %q, want sha256 of the token", base.token)
	}

	if d := wo.Observe(ctx, private, base); d.HasError() {
		t.Fatalf("Observe: %v", d)
	}

	rotated := newExternalKubernetesDigest(map[string]any{"apiUrl": "u", "apiToken": "NEW", "serviceAccess": "kc"})

	drifted, d := wo.CheckDrift(ctx, private, rotated)
	if d.HasError() {
		t.Fatalf("CheckDrift: %v", d)
	}

	if len(drifted) != 1 || drifted[0] != externalKubernetesTokenAttr {
		t.Fatalf("expected only %q drifted, got %v", externalKubernetesTokenAttr, drifted)
	}

	// No config at all: nothing can be concluded.
	for _, cfg := range []map[string]any{nil, {"apiUrl": "u"}} {
		if _, present := externalKubernetesTokenExtractor(newExternalKubernetesDigest(cfg)); present {
			t.Errorf("config %v must not be present", cfg)
		}
	}

	// The wrong response type is not present either.
	if _, present := externalKubernetesAccessExtractor(&clusterHostDigest{present: true}); present {
		t.Error("a host digest must not satisfy the external extractor")
	}
}

// TestUnitIsExternalKubernetes: the typed block or the type code identifies an
// external registration; an HVM cluster is not one.
func TestUnitIsExternalKubernetes(t *testing.T) {
	t.Parallel()

	var hvm ClusterModel
	hvm.ConfigExternalKubernetes = NewConfigExternalKubernetesValueNull()
	hvm.ClusterTypeCode = basetypes.NewStringValue(clusterTypeCodeMVM)

	if isExternalKubernetes(hvm) {
		t.Error("HVM cluster reported as external Kubernetes")
	}

	var generic ClusterModel
	generic.ConfigExternalKubernetes = NewConfigExternalKubernetesValueNull()
	generic.ClusterTypeCode = basetypes.NewStringValue(clusterTypeCodeExternalKubernetes)

	if !isExternalKubernetes(generic) {
		t.Error("generic-config external cluster not recognised by type code")
	}

	var typed ClusterModel
	typed.ConfigExternalKubernetes = externalValue("https://u", "", "")
	typed.ClusterTypeCode = basetypes.NewStringNull()

	if !isExternalKubernetes(typed) {
		t.Error("typed block not recognised")
	}
}
