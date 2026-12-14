// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
)

func TestUnitExternalClusterImportRead(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/api/clusters/5":
			fmt.Fprint(writer, `{"cluster":{"id":5,"name":"existing","type":{"name":"External Kubernetes Cluster"},
				"zone":{"id":1},"site":{"id":1},"layout":{"id":157},"serviceUrl":"https://kubernetes:6443",
				"config":{"apiUrl":"https://kubernetes:6443","apiToken":"secret-token","serviceAccess":"secret-config"},
				"servers":[{"id":17}]}}`)
		case "/api/servers/17":
			fmt.Fprint(writer, `{"server":{"id":17,"plan":{"id":4}}}`)
		case "/api/clusters/5/host-profile":
			// Every cluster read asks for the attached host profile; none here.
			writer.WriteHeader(http.StatusNotFound)
		default:
			t.Errorf("unexpected path %s", request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	configuration := sdk.NewConfiguration()
	configuration.Servers = sdk.ServerConfigurations{{URL: server.URL}}
	state, _, found, diagnostics := getClusterAsState(context.Background(), 5, sdk.NewAPIClient(configuration), ClusterModel{}, true)
	if diagnostics.HasError() || !found {
		t.Fatalf("read failed: found=%v diagnostics=%v", found, diagnostics)
	}
	if !state.Config.IsNull() || !state.ConfigExternalKubernetes.ApiTokenWo.IsNull() ||
		!state.ConfigExternalKubernetes.ServiceAccessWo.IsNull() {
		t.Fatal("import copied credentials into state")
	}
	if state.ConfigExternalKubernetes.ApiUrl.ValueString() != "https://kubernetes:6443" {
		t.Fatal("import lost the API URL")
	}
	if state.Server.ServicePlanId.ValueInt64() != 4 {
		t.Fatal("import lost the external service plan")
	}
	if !state.HostProfileId.IsNull() {
		t.Fatal("import recorded a host profile the cluster does not have")
	}
}
