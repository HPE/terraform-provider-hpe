// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// sdnFakeHandler serves one cluster (4) with one mvmHost (11) whose SDN
// state and the cluster's SDN config the test chooses. Every request is a
// GET: the SDN checks never mutate appliance state.
func sdnFakeHandler(t *testing.T, clusterConfig, hostConfig map[string]any, nic string, alarms []map[string]any) http.HandlerFunc {
	t.Helper()

	return func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method, "the SDN checks must never mutate appliance state")
		switch r.URL.Path {
		case "/api/clusters/4":
			_ = json.NewEncoder(w).Encode(map[string]any{"cluster": map[string]any{"id": 4, "config": clusterConfig}})
		case "/api/servers":
			_, _ = w.Write([]byte(`{"servers":[{"id":11,"name":"host","sshHost":"192.0.2.1",
			"computeServerType":{"code":"mvmHost"},"serverGroup":{"id":4}}],"meta":{"total":1}}`))
		case "/api/servers/11":
			_ = json.NewEncoder(w).Encode(map[string]any{"server": map[string]any{
				"id": 11, "name": "host", "config": hostConfig, "interfaces": []map[string]any{{"name": nic}},
			}})
		case "/api/health/alarms":
			_ = json.NewEncoder(w).Encode(map[string]any{"alarms": alarms})
		case "/api/clusters/4/history":
			_ = json.NewEncoder(w).Encode(map[string]any{"processes": []any{}})
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

// registeredHost is a host the SDN plugin has fully onboarded with
// controller 4.
func registeredHost() map[string]any {
	return map[string]any{
		"vtep_ip": "10.30.0.12", "sdn_hostname": "host", "sdn_installed_controller_id": "4",
		"sdn_installed_plugin_version": "1.1.0", "sdn_installed_controller_version": "9.1.0",
		"sdn_installed_stamped_at": "2026-11-25T12:00:00Z", "sdn_memory_reserved": 5368709120.0,
	}
}

func TestUnitHVMSDNQuiescence(t *testing.T) {
	t.Parallel()
	enabled := map[string]any{"cn2Status": "enabled", "cn2NetworkServerId": "4"}
	none := map[string]any{}
	withKeys := func(base map[string]any, extra map[string]any) map[string]any {
		merged := map[string]any{}
		for k, v := range base {
			merged[k] = v
		}
		for k, v := range extra {
			merged[k] = v
		}

		return merged
	}
	otherController := withKeys(registeredHost(), map[string]any{"sdn_installed_controller_id": "9"})
	for _, tc := range []struct {
		name                      string
		clusterConfig, hostConfig map[string]any
		nic                       string
		refused                   bool
		enabled                   bool
	}{
		{"plain HVM", none, none, "eth0", false, false},
		{"enabled and registered", enabled, registeredHost(), "vhost0", false, true},
		{"enabled, onboarding unfinished or failed", enabled, none, "eth0", true, true},
		{"enabled, dataplane without stamps", enabled, map[string]any{"sdn_hostname": "host"}, "vhost0", true, true},
		{"enabled, registered with another controller", enabled, otherController, "vhost0", true, true},
		{"enabled without a controller", map[string]any{"cn2Status": "enabled"}, registeredHost(), "vhost0", true, true},
		{
			"plugin operation in progress", withKeys(enabled, map[string]any{"cn2Operation": "upgrade"}),
			registeredHost(), "vhost0", true, true,
		},
		{
			"plugin phase in progress", withKeys(enabled, map[string]any{"cn2OperationPhase": "onboarding_hosts"}),
			registeredHost(), "vhost0", true, true,
		},
		{"onboarding the cluster", withKeys(enabled, map[string]any{"cn2Status": "provisioning"}), none, "eth0", true, false},
		{"offboarding the cluster", map[string]any{"cn2Status": "deprovisioning"}, registeredHost(), "vhost0", true, false},
		{"unknown status", map[string]any{"cn2Status": true}, none, "eth0", true, false},
		{"stale association", map[string]any{"cn2Status": "disabled", "cn2NetworkServerId": "4"}, none, "eth0", true, false},
		{"stale networks", map[string]any{"cn2Status": "disabled", "cn2Networks": "[{}]"}, none, "eth0", true, false},
		{
			"disabled, host stamp remains",
			map[string]any{"cn2Status": "disabled"},
			map[string]any{"sdn_installed_controller_id": "4"},
			"eth0", true, false,
		},
		{"disabled, VTEP remains", none, map[string]any{"vtep_ip": "10.30.0.12"}, "eth0", true, false},
		{"disabled, dataplane remains", none, none, "vhost0", true, false},
		{
			"completed offboard",
			map[string]any{"cn2Status": "disabled", "cn2NetworkServerId": nil, "cn2Networks": nil},
			map[string]any{"sdn_memory_reserved": 0, "sdn_hostname": "host"},
			"eth0", false, false,
		},
		{"incomplete cluster read", nil, none, "eth0", true, false},
		{"incomplete host read", none, nil, "eth0", true, false},
		{"unnamed interface", none, none, "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := testClient(t, sdnFakeHandler(t, tc.clusterConfig, tc.hostConfig, tc.nic, nil))
			association, err := checkHVMSDNQuiescent(context.Background(), client, 4)
			require.Equal(t, tc.refused, err != nil, "error: %v", err)
			require.Equal(t, tc.enabled, association.enabled())
		})
	}
}

// The onboarding wait ends when the plugin has stamped the host, at once
// on a pre-flight alarm raised for the host since the add began, and with
// the timeout otherwise; alarms for other hosts, other controllers or
// earlier attempts are ignored, as is an appliance that refuses the list.
func TestUnitHVMSDNOnboardingWait(t *testing.T) {
	oldTimeout, oldPoll := hvmSDNOnboardTimeout, hvmHostPollInterval
	hvmSDNOnboardTimeout, hvmHostPollInterval = 600*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { hvmSDNOnboardTimeout, hvmHostPollInterval = oldTimeout, oldPoll })

	association := hvmSDNAssociation{status: "enabled", networkServerID: "4"}
	started := time.Now()
	recent := started.Add(30 * time.Second).UTC().Format("2006-01-02T15:04:05Z0700")
	old := started.Add(-time.Hour).UTC().Format(time.RFC3339)
	const forHost, forOther = "SDN Dataplane Pre-flight Failure on host", "SDN Dataplane Pre-flight Failure on other"
	alarms := func(name, category, at string) []map[string]any {
		return []map[string]any{{"id": 77, "name": name, "category": category, "startDate": at, "status": "error"}}
	}

	for _, tc := range []struct {
		name         string
		readsToStamp int // host reads before the plugin's stamps appear; 0 never
		alarms       []map[string]any
		alarmsStatus int
		wantErr      string
	}{
		{"registered after a few reads", 3, nil, 0, ""},
		{"pre-flight alarm", 0, alarms(forHost, "sdn.alarm.4", recent), 0, "raised alarm 77"},
		{"alarm for another host", 0, alarms(forOther, "sdn.alarm.4", recent), 0, "did not register"},
		{"alarm for another controller", 0, alarms(forHost, "sdn.alarm.9", recent), 0, "did not register"},
		{"alarm from an earlier attempt", 0, alarms(forHost, "sdn.alarm.4", old), 0, "did not register"},
		{"alarm without a readable time", 0, alarms(forHost, "sdn.alarm.4", ""), 0, "did not register"},
		{"alarms refused", 0, nil, http.StatusForbidden, "did not register"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			reads := 0
			client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, http.MethodGet, r.Method)
				switch r.URL.Path {
				case "/api/servers":
					_, _ = w.Write([]byte(`{"servers":[{"id":11,"name":"host","sshHost":"192.0.2.1","status":"provisioned",
					"computeServerType":{"code":"mvmHost"},"serverGroup":{"id":4}}],"meta":{"total":1}}`))
				case "/api/servers/11":
					mu.Lock()
					reads++
					config := map[string]any{}
					if tc.readsToStamp > 0 && reads >= tc.readsToStamp {
						config = registeredHost()
					}
					mu.Unlock()
					_ = json.NewEncoder(w).Encode(map[string]any{"server": map[string]any{
						"id": 11, "name": "host", "config": config, "interfaces": []map[string]any{{"name": "eth0"}},
					}})
				case "/api/health/alarms":
					require.Equal(t, "host", r.URL.Query().Get("phrase"))
					if tc.alarmsStatus != 0 {
						w.WriteHeader(tc.alarmsStatus)

						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"alarms": tc.alarms})
				default:
					t.Errorf("unexpected request: %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			err := waitForHVMHostSDN(context.Background(), client, 4, netip.MustParseAddr("192.0.2.1"), association, started)
			if tc.wantErr == "" {
				require.NoError(t, err)

				return
			}
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestUnitHVMSDNRemovalSettles(t *testing.T) {
	old := hvmSDNOffboardGrace
	hvmSDNOffboardGrace = 50 * time.Millisecond
	t.Cleanup(func() { hvmSDNOffboardGrace = old })

	started := time.Now()
	require.NoError(t, settleHVMSDNRemoval(context.Background(), hvmSDNAssociation{status: "enabled", networkServerID: "4"}, "host"))
	require.GreaterOrEqual(t, time.Since(started), 50*time.Millisecond, "an SDN-enabled cluster's removal must wait the quiet period")

	started = time.Now()
	require.NoError(t, settleHVMSDNRemoval(context.Background(), hvmSDNAssociation{}, "host"))
	require.Less(t, time.Since(started), 50*time.Millisecond, "a cluster without SDN has no quiet period")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, settleHVMSDNRemoval(ctx, hvmSDNAssociation{status: "enabled", networkServerID: "4"}, "host"), context.Canceled)
}

// A host that is not registered with the SDN controller is exempt from the
// quiescence check only when its own add failed in the post-provision steps:
// a history entry with its server id, or -- on an appliance whose history
// carries no server ids -- one under its name that started after the host's
// record was created. An earlier host's failure under the same name, or a
// name match for a host whose creation time is unknown, does not pass.
func TestUnitHVMSDNFailedAddCorrelation(t *testing.T) {
	t.Parallel()
	created := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	failed := func(serverID any, started time.Time) map[string]any {
		entry := map[string]any{
			"id": 601, "status": "failed", "displayName": "host", "startDate": started.Format(time.RFC3339),
			"processType": map[string]any{"code": "postProvisionServer", "name": "Post-Provision"},
		}
		if serverID != nil {
			entry["serverId"] = serverID
		}

		return entry
	}
	handler := func(history []map[string]any, dateCreated any) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/clusters/4":
				_ = json.NewEncoder(w).Encode(map[string]any{"cluster": map[string]any{
					"id": 4, "config": map[string]any{"cn2Status": "enabled", "cn2NetworkServerId": "4"},
				}})
			case "/api/servers":
				_, _ = w.Write([]byte(`{"servers":[{"id":11,"name":"host","sshHost":"192.0.2.1",
				"computeServerType":{"code":"mvmHost"},"serverGroup":{"id":4}}],"meta":{"total":1}}`))
			case "/api/servers/11":
				server := map[string]any{
					"id": 11, "name": "host", "config": map[string]any{}, "interfaces": []map[string]any{{"name": "eth0"}},
				}
				if dateCreated != nil {
					server["dateCreated"] = dateCreated
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"server": server})
			case "/api/clusters/4/history":
				_ = json.NewEncoder(w).Encode(map[string]any{"processes": history})
			default:
				t.Errorf("unexpected request: %s", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}
	}
	for _, tc := range []struct {
		name    string
		history []map[string]any
		created any
		exempt  bool
	}{
		{"failed under its id", []map[string]any{failed(11, created.Add(-time.Hour))}, created, true},
		{"another server failed", []map[string]any{failed(12, created.Add(time.Minute))}, created, false},
		{"failed under its name after it was created", []map[string]any{failed(nil, created.Add(time.Minute))}, created, true},
		{"an earlier host's failure under its name", []map[string]any{failed(nil, created.Add(-time.Hour))}, created, false},
		{"failed under its name, creation time unknown", []map[string]any{failed(nil, created.Add(time.Minute))}, nil, false},
		{"no failure", nil, created, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := testClient(t, handler(tc.history, tc.created))
			_, err := checkHVMSDNQuiescent(context.Background(), client, 4)
			if tc.exempt {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, "not fully registered")
			}
		})
	}
}
