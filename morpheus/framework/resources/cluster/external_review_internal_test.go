// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/wodigest"
)

func TestUnitExternalLayoutLookupFailures(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name      string
		status    int
		body      string
		wantError bool
	}{
		{"external", 200, `{"layout":{"provisionType":{"code":"external"}}}`, false},
		{"other", 200, `{"layout":{"provisionType":{"code":"mvm"}}}`, true},
		{"missing type", 200, `{"layout":{}}`, false},
		{"missing layout", 200, `{}`, true},
		{"malformed", 200, `{`, true},
		{"not found", 404, `{}`, false},
		{"unauthorized", 401, `{}`, true},
		{"forbidden", 403, `{}`, true},
		{"server failure", 500, `{}`, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
				writer.Header().Set("Content-Type", "application/json")
				writer.WriteHeader(test.status)
				fmt.Fprint(writer, test.body)
			}))
			defer server.Close()
			configuration := sdk.NewConfiguration()
			configuration.Servers = sdk.ServerConfigurations{{URL: server.URL}}
			diagnostics := requireExternalLayout(context.Background(), sdk.NewAPIClient(configuration), 157)
			if diagnostics.HasError() != test.wantError {
				t.Fatalf("error=%v, want %v: %v", diagnostics.HasError(), test.wantError, diagnostics)
			}
			server.Close()
			if !requireExternalLayout(context.Background(), sdk.NewAPIClient(configuration), 157).HasError() {
				t.Fatal("transport failure bypassed layout validation")
			}
		})
	}
}

func TestUnitExternalPartialCredentialEcho(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name      string
		config    map[string]any
		wantDrift string
	}{
		{"token only", map[string]any{"apiToken": "token"}, ""},
		{"access only", map[string]any{"serviceAccess": "access"}, ""},
		{"omitted", nil, ""},
		{"invalid type", map[string]any{"apiToken": 1}, ""},
		{"token cleared", map[string]any{"apiToken": ""}, externalKubernetesTokenAttr},
		{"access cleared", map[string]any{"serviceAccess": ""}, externalKubernetesAccessAttr},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			private := newMapPrivate()
			seed := wodigest.Compute(wodigest.Attrs{
				externalKubernetesTokenAttr:  "token",
				externalKubernetesAccessAttr: "access",
			}, wo.Immutable)
			if diagnostics := wodigest.Store(ctx, private, wo.Key(), seed); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			baseline := newExternalKubernetesDigest(map[string]any{"apiToken": "token", "serviceAccess": "access"})
			if diagnostics := wo.Observe(ctx, private, baseline); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			drifted, diagnostics := wo.CheckDrift(ctx, private, newExternalKubernetesDigest(test.config))
			if diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			if test.wantDrift == "" {
				if len(drifted) != 0 {
					t.Fatalf("omitted credentials reported as drift: %v", drifted)
				}
			} else if len(drifted) != 1 || drifted[0] != test.wantDrift {
				t.Fatalf("drift=%v, want only %s", drifted, test.wantDrift)
			}
		})
	}
}

func TestUnitGenericExternalRetainsHostDigest(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/api/clusters/5":
			fmt.Fprint(writer, `{"cluster":{"servers":[{"id":17}]}}`)
		case "/api/servers/17":
			fmt.Fprint(writer, `{"server":{"sshPasswordHash":"host-hash"}}`)
		default:
			t.Errorf("unexpected path %s", request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	configuration := sdk.NewConfiguration()
	configuration.Servers = sdk.ServerConfigurations{{URL: server.URL}}
	state := ClusterModel{
		ClusterTypeCode:          types.StringValue(clusterTypeCodeExternalKubernetes),
		ConfigExternalKubernetes: NewConfigExternalKubernetesValueNull(),
	}
	read := clusterRead{apiConfig: map[string]any{"apiToken": "token"}}
	digest := driftDigest(context.Background(), sdk.NewAPIClient(configuration), 5, state, read)
	if hash, present := clusterHostHashExtractor(digest); !present || hash != `{"17":"host-hash"}` {
		t.Fatalf("generic host baseline lost: %q, present=%v", hash, present)
	}
	if _, present := externalKubernetesTokenExtractor(digest); present {
		t.Fatal("generic credentials entered write-only tracking")
	}
	state.ConfigExternalKubernetes = externalValue("https://u", "", "")
	digest = driftDigest(context.Background(), nil, 5, state, read)
	if _, present := externalKubernetesTokenExtractor(digest); !present {
		t.Fatal("typed credentials were not tracked")
	}
}

func TestUnitReadPreservesAbsentServer(t *testing.T) {
	t.Parallel()

	for _, code := range []string{clusterTypeCodeMVM, clusterTypeCodeKubernetes, clusterTypeCodeExternalKubernetes} {
		state, diagnostics := buildReadClusterServer(context.Background(), ClusterModel{
			Name:            types.StringValue("existing"),
			ClusterTypeCode: types.StringValue(code),
			Server:          NewServerValueNull(),
		})
		if diagnostics.HasError() || !state.IsNull() {
			t.Fatalf("%s: absent optional server became populated: %v", code, diagnostics)
		}
	}
}
