// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUnitHVMLiveBarrier(t *testing.T) {
	t.Parallel()
	const moveOff = `{"server":{"movePoweredOff":true}}`
	for _, tc := range []struct {
		name, method, path, body  string
		writes, evacuate, allowed bool
	}{
		{"read", http.MethodGet, "/api/clusters/4", "", false, false, true},
		{"maintenance without evacuation", http.MethodPut, "/api/servers/145/maintenance", moveOff, true, false, false},
		{"maintenance on the approved host", http.MethodPut, "/api/servers/145/maintenance", moveOff, true, true, true},
		{"maintenance on another host", http.MethodPut, "/api/servers/12/maintenance", moveOff, true, true, false},
		{"maintenance leaving powered-off guests", http.MethodPut, "/api/servers/145/maintenance", `{"server":{}}`, true, true, false},
		{"maintenance with query", http.MethodPut, "/api/servers/145/maintenance?force=true", moveOff, true, true, false},
		{"leave maintenance", http.MethodPut, "/api/servers/145/leave-maintenance", "", true, true, false},
		{"maintenance read-only phase", http.MethodPut, "/api/servers/145/maintenance", moveOff, false, true, false},
		{"cluster create", http.MethodPost, "/api/clusters", "{}", true, false, false},
		{"cluster delete", http.MethodDelete, "/api/clusters/4", "", true, false, false},
		{"cluster update", http.MethodPut, "/api/clusters/4", "{}", true, false, false},
		{"other host", http.MethodDelete, "/api/servers/12", "", true, false, false},
		{"unsafe defaults", http.MethodDelete, "/api/servers/145", "", true, false, false},
		{"force", http.MethodDelete, "/api/servers/145?force=true", "", true, false, false},
		{"explicit preserve", http.MethodDelete, "/api/servers/145?removeResources=false&removeInstances=false&preserveVolumes=true&releaseFloatingIps=false", "", true, false, true},
		{"delete body", http.MethodDelete, "/api/servers/145?removeResources=false&removeInstances=false&preserveVolumes=true&releaseFloatingIps=false", `{"force":true}`, true, false, false},
		{"read-only phase", http.MethodDelete, "/api/servers/145?removeResources=false&removeInstances=false&preserveVolumes=true&releaseFloatingIps=false", "", false, false, false},
		{
			"multiple add", http.MethodPost, "/api/clusters/4/servers",
			`{"server":{"sshHost":"192.0.2.1","name":"a","hostname":"a","nodeCount":2,"serverType":{"id":18}}}`, true, false, false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			require.Equal(t, tc.allowed, allowHVMTestRequest(req, 4, 145, "192.0.2.1", tc.writes, tc.evacuate))
		})
	}
}

func TestUnitHVMLivePlanBarrier(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, plan string
		allowed    bool
	}{
		{"missing changes", `{}`, false},
		{"replacement", `{"resource_changes":[{"address":"hpe_morpheus_cluster.existing",
		"change":{"actions":["delete","create"]}}]}`, false},
		{"destroy", `{"resource_changes":[{"address":"hpe_morpheus_cluster.existing","change":{"actions":["delete"]}}]}`, false},
		{"other resource", `{"resource_changes":[{"address":"hpe_morpheus_instance.other","change":{"actions":["no-op"]}}]}`, false},
		{"unrelated config", `{"resource_changes":[{"address":"hpe_morpheus_cluster.existing","change":{"actions":["update"],
		"before":{"name":"a","server":{"ssh_hosts":[]}},"after":{"name":"b","server":{"ssh_hosts":[]}}}}]}`, false},
		{"host-only", `{"resource_changes":[{"address":"hpe_morpheus_cluster.existing","change":{"actions":["update"],
		"before":{"name":"a","server":{"ssh_hosts":[1]}},"after":{"name":"a","server":{"ssh_hosts":[]}}}}]}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) { require.Equal(t, !tc.allowed, verifyHVMLivePlan([]byte(tc.plan), true) != nil) })
	}
}
