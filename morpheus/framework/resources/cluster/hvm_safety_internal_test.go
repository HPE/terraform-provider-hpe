// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/require"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
)

func TestUnitHVMScalingEligibility(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("testdata/hvm_layout_2.json")
	require.NoError(t, err)
	for _, tc := range []struct {
		name      string
		version   *string
		want      bool
		wantError bool
	}{
		{"supported", sdk.PtrString("2.0"), true, false},
		{"older", sdk.PtrString("1.3"), false, false},
		{"absent", nil, false, true},
		{"malformed", sdk.PtrString("invalid"), false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var response sdk.GetClusterLayout200Response
			require.NoError(t, json.Unmarshal(raw, &response))
			response.Layout.ClusterVersion = tc.version
			ok, err := eligibleHVMLayout(response.Layout)
			require.Equal(t, tc.want, ok)
			require.Equal(t, tc.wantError, err != nil)
		})
	}
}

func TestUnitHVMAddTypeMustComeFromEligibleResponse(t *testing.T) {
	t.Parallel()
	for _, version := range []string{"2.0", "1.3"} {
		t.Run(version, func(t *testing.T) {
			raw, err := os.ReadFile("testdata/hvm_layout_2.json")
			require.NoError(t, err)
			var response sdk.GetClusterLayout200Response
			require.NoError(t, json.Unmarshal(raw, &response))
			response.Layout.ClusterVersion = &version
			client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, http.MethodGet, r.Method)
				_ = json.NewEncoder(w).Encode(response)
			})
			id, err := hvmScalingWorkerType(context.Background(), client, 100)
			if version == "2.0" {
				require.NoError(t, err)
				require.Equal(t, int64(18), id)
			} else {
				require.Error(t, err)
				require.Zero(t, id)
			}
		})
	}
}

func TestUnitHVMInventoryCompleteness(t *testing.T) {
	t.Parallel()
	page := func(total int64, ids ...int64) *sdk.ListHosts200Response {
		rows := make([]sdk.ListHosts200ResponseAllOfServersInner, 0, len(ids))
		for _, id := range ids {
			rows = append(rows, sdk.ListHosts200ResponseAllOfServersInner{Id: sdk.PtrInt64(id)})
		}

		return &sdk.ListHosts200Response{Servers: rows, Meta: &sdk.ListApprovals200ResponseAllOfMeta{Total: &total}}
	}
	for _, tc := range []struct {
		name      string
		pages     []*sdk.ListHosts200Response
		wantError bool
	}{
		{"server caps page", []*sdk.ListHosts200Response{page(3, 1), page(3, 2), page(3, 3)}, false},
		{"empty", []*sdk.ListHosts200Response{page(0)}, false},
		{"nil", []*sdk.ListHosts200Response{nil}, true},
		{"metadata absent", []*sdk.ListHosts200Response{{}}, true},
		{"rows without a total", []*sdk.ListHosts200Response{{
			Servers: []sdk.ListHosts200ResponseAllOfServersInner{{Id: sdk.PtrInt64(1)}},
			Meta:    &sdk.ListApprovals200ResponseAllOfMeta{Offset: sdk.PtrInt64(0)},
		}}, true},
		{"rows without metadata", []*sdk.ListHosts200Response{{
			Servers: []sdk.ListHosts200ResponseAllOfServersInner{{Id: sdk.PtrInt64(1)}},
		}}, true},
		{"negative total", []*sdk.ListHosts200Response{page(-1, 1)}, true},
		{"early empty", []*sdk.ListHosts200Response{page(2, 1), page(2)}, true},
		{"ignored offset", []*sdk.ListHosts200Response{page(2, 1), page(2, 1)}, true},
		{"changing total", []*sdk.ListHosts200Response{page(2, 1), page(3, 2)}, true},
		{"missing id", []*sdk.ListHosts200Response{page(1, 0)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			index := 0
			_, err := completeHVMInventory(context.Background(), func(offset int64) (*sdk.ListHosts200Response, error) {
				require.Equal(t, int64(index), offset)
				if index >= len(tc.pages) {
					return nil, fmt.Errorf("unexpected page")
				}
				result := tc.pages[index]
				index++

				return result, nil
			})
			require.Equal(t, tc.wantError, err != nil)
		})
	}
}

func TestUnitHVMAliasCannotDeleteDesiredHost(t *testing.T) {
	t.Parallel()
	a, b := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")
	hosts := []hvmHost{{id: 17, name: "same-host", addresses: []netip.Addr{a, b}}}
	require.Error(t, validateHVMIdentities(hosts, map[netip.Addr]sshHostEntry{b: {}}, []netip.Addr{a}))
	require.Error(t, validateHVMIdentities(hosts, map[netip.Addr]sshHostEntry{a: {}, b: {}}, nil))
	require.NoError(t, validateHVMIdentities(hosts, map[netip.Addr]sshHostEntry{a: {}}, nil))
}

func TestUnitHVMUnnamedStoppedChildPreventsRemoval(t *testing.T) {
	t.Parallel()
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "17", r.URL.Query().Get("parentServerId"))
		_, _ = w.Write([]byte(`{"servers":[{"id":99,"powerState":"off","parentServer":{"id":17}}],"meta":{"total":1}}`))
	})
	names, err := hvmHostVMs(context.Background(), client, 17)
	require.NoError(t, err)
	require.Equal(t, []string{"server 99 (unnamed)"}, names)
}

func TestUnitHVMImportNullsAndSecrets(t *testing.T) {
	t.Parallel()
	value, diags := importHVMConfig(context.Background(), map[string]any{"apiToken": "secret", "sshPassword": "secret"})
	require.False(t, diags.HasError(), "%v", diags)
	require.True(t, value.ComputeVlans.IsNull())
	require.True(t, value.CreateUser.IsNull())
	require.True(t, value.VcpuPlacementMode.IsNull())
	object, diags := value.ToObjectValue(context.Background())
	require.False(t, diags.HasError())
	require.NotContains(t, object.String(), "secret")
}

func TestUnitHVMFailureDetailWithholdsScriptSecrets(t *testing.T) {
	t.Parallel()
	client := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"processes": []map[string]any{{
			"id": 12, "status": "failed", "displayName": "host", "message": "PASSWORD=do-not-print",
			"events": []map[string]any{{"status": "failed", "error": "TOKEN=do-not-print"}},
		}}})
	})
	detail := clusterFailureDetail(context.Background(), client, 4, "host")
	require.Contains(t, detail, "history entry 12")
	require.NotContains(t, detail, "do-not-print")
	require.NotContains(t, detail, "TOKEN")
}

func TestUnitHVMImportRejectsConflictingSharedSettings(t *testing.T) {
	t.Parallel()
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/servers" {
			_, _ = w.Write([]byte(`{"servers":[{"id":11,"name":"a","sshHost":"192.0.2.1","status":"provisioned",
			"computeServerType":{"code":"mvmHost"},"serverGroup":{"id":4}},
			{"id":12,"name":"b","sshHost":"192.0.2.2","status":"provisioned",
			"computeServerType":{"code":"mvmHost"},"serverGroup":{"id":4}}],"meta":{"total":2}}`))

			return
		}
		id, username := 11, "first-user"
		if r.URL.Path == "/api/servers/12" {
			id, username = 12, "other-user"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"server": map[string]any{
			"id": id, "plan": map[string]any{"id": 2}, "sshUsername": username,
			"sshPassword": "never-in-state", "apiKey": "never-in-state",
		}})
	})
	state, diags := importHVMServer(context.Background(), client, 4)
	require.True(t, diags.HasError())
	require.True(t, state.IsNull())
	require.Contains(t, diags.Errors()[0].Detail(), "ssh_username")
	require.NotContains(t, diags.Errors()[0].Detail(), "other-user")
}

// Host removal relies on an inventory the API user can see in full. The
// visibility check must refuse every identity that cannot prove that: a
// sub-tenant, a second role, a missing or partial permission, an unreadable
// whoami. Only the master-tenant System Admin acting alone, with the four
// inventory permissions at full access, passes.
func TestUnitHVMRemovalVisibility(t *testing.T) {
	t.Parallel()
	const fullPermissions = `[{"code":"admin-accounts","access":"full"},{"code":"admin-servers","access":"full"},
		{"code":"ComputeSite","access":"full"},{"code":"ComputeZone","access":"full"}]`
	whoami := func(master bool, roles, permissions string) string {
		return fmt.Sprintf(`{"isMasterAccount":%t,"user":{"roles":%s},"permissions":%s}`, master, roles, permissions)
	}
	systemAdmin := `[{"authority":"System Admin"}]`
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		allowed bool
	}{
		{"master System Admin with full permissions", http.StatusOK, whoami(true, systemAdmin, fullPermissions), true},
		{"sub-tenant", http.StatusOK, whoami(false, systemAdmin, fullPermissions), false},
		{
			"second role", http.StatusOK,
			whoami(true, `[{"authority":"System Admin"},{"authority":"Operator"}]`, fullPermissions), false,
		},
		{"other role", http.StatusOK, whoami(true, `[{"authority":"Cluster Admin"}]`, fullPermissions), false},
		{"no roles", http.StatusOK, whoami(true, `[]`, fullPermissions), false},
		{"missing permission", http.StatusOK, whoami(true, systemAdmin,
			`[{"code":"admin-accounts","access":"full"},{"code":"admin-servers","access":"full"},
			{"code":"ComputeSite","access":"full"}]`), false},
		{"read-only permission", http.StatusOK, whoami(true, systemAdmin,
			`[{"code":"admin-accounts","access":"full"},{"code":"admin-servers","access":"read"},
			{"code":"ComputeSite","access":"full"},{"code":"ComputeZone","access":"full"}]`), false},
		{"no permissions", http.StatusOK, whoami(true, systemAdmin, `[]`), false},
		{"whoami forbidden", http.StatusForbidden, `{"success":false}`, false},
		{"whoami unavailable", http.StatusInternalServerError, ``, false},
		{"empty body", http.StatusOK, `{}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "/api/whoami", r.URL.Path)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			err := requireHVMRemovalVisibility(context.Background(), client)
			require.Equal(t, tc.allowed, err == nil, "error: %v", err)
		})
	}
}

// The last hypervisor of a cluster is never removed, whatever the plan asks:
// the refusal comes before any inventory of its guests and before any
// delete. Reached directly, since a plan always adds a replacement first.
func TestUnitHVMLastHostRefused(t *testing.T) {
	t.Parallel()
	var deletes, guestLists int
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodDelete:
			deletes++
			w.WriteHeader(http.StatusForbidden)
		case r.URL.Path == "/api/whoami":
			_, _ = w.Write([]byte(`{"isMasterAccount":true,"user":{"roles":[{"authority":"System Admin"}]},
			"permissions":[{"code":"admin-accounts","access":"full"},{"code":"admin-servers","access":"full"},
			{"code":"ComputeSite","access":"full"},{"code":"ComputeZone","access":"full"}]}`))
		case r.URL.Path == "/api/clusters/4":
			_, _ = w.Write([]byte(`{"cluster":{"id":4,"name":"hvm","status":"ok","config":{}}}`))
		case r.URL.Path == "/api/servers" && r.URL.Query().Get("parentServerId") != "":
			guestLists++
			_, _ = w.Write([]byte(`{"servers":[],"meta":{"total":0}}`))
		case r.URL.Path == "/api/servers":
			_, _ = w.Write([]byte(`{"servers":[{"id":11,"name":"host","sshHost":"192.0.2.1","status":"provisioned",
			"computeServerType":{"code":"mvmHost"},"serverGroup":{"id":4}}],"meta":{"total":1}}`))
		case r.URL.Path == "/api/servers/11":
			_, _ = w.Write([]byte(`{"server":{"id":11,"name":"host","config":{},"interfaces":[{"name":"eth0"}]}}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
	})
	diags := removeHVMHost(context.Background(), client, 4, netip.MustParseAddr("192.0.2.1"), true)
	require.True(t, diags.HasError())
	require.Contains(t, diags.Errors()[0].Detail(), "last HVM hypervisor")
	require.Zero(t, deletes, "the last host must not be deleted")
	require.Zero(t, guestLists, "the refusal must come before the host's guests are read")
}

// server.lvm_enabled unset and false are the same setting, so state recorded
// before the default existed (null), or by an import, must not replace the
// cluster against a configuration that omits it or says false; a change to
// or from true still does. Both the attribute's and the server object's
// replacement checks must agree.
func TestUnitHVMLvmEnabledReplacement(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	raw := tftypes.NewValue(tftypes.Object{AttributeTypes: map[string]tftypes.Type{}}, map[string]tftypes.Value{})
	modifier := lvmEnabledRequiresReplace()
	for _, tc := range []struct {
		name        string
		state, plan types.Bool
		replace     bool
	}{
		{"null to false (state before the default)", types.BoolNull(), types.BoolValue(false), false},
		{"false to null", types.BoolValue(false), types.BoolNull(), false},
		{"false to false", types.BoolValue(false), types.BoolValue(false), false},
		{"null to true", types.BoolNull(), types.BoolValue(true), true},
		{"false to true", types.BoolValue(false), types.BoolValue(true), true},
		{"true to false", types.BoolValue(true), types.BoolValue(false), true},
		{"true to null", types.BoolValue(true), types.BoolNull(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			resp := &planmodifier.BoolResponse{PlanValue: tc.plan}
			modifier.PlanModifyBool(ctx, planmodifier.BoolRequest{
				Path:       path.Root("server").AtName("lvm_enabled"),
				StateValue: tc.state, PlanValue: tc.plan, ConfigValue: tc.plan,
				State: tfsdk.State{Raw: raw}, Plan: tfsdk.Plan{Raw: raw},
			}, resp)
			require.Equal(t, tc.replace, resp.RequiresReplace)
		})
	}

	// The server object's own check sees unset and false as equal too.
	server := func(lvm types.Bool) types.Object {
		return types.ObjectValueMust(map[string]attr.Type{
			"lvm_enabled":   types.BoolType,
			"ssh_username":  types.StringType,
			"ssh_hosts":     types.SetType{ElemType: SshHostsValue{}.Type(ctx)},
			"ssh_hosts_all": types.SetType{ElemType: SshHostsAllValue{}.Type(ctx)},
		}, map[string]attr.Value{
			"lvm_enabled":   lvm,
			"ssh_username":  types.StringValue("ubuntu"),
			"ssh_hosts":     types.SetNull(SshHostsValue{}.Type(ctx)),
			"ssh_hosts_all": types.SetNull(SshHostsAllValue{}.Type(ctx)),
		})
	}
	require.True(t, withoutServerHosts(ctx, server(types.BoolNull())).Equal(withoutServerHosts(ctx, server(types.BoolValue(false)))))
	require.False(t, withoutServerHosts(ctx, server(types.BoolNull())).Equal(withoutServerHosts(ctx, server(types.BoolValue(true)))))
}

// A maintenance job a previous apply queued is still running when the
// evacuation starts: no second request is made, and should that job fail
// before the first poll, the failure is reported at once -- not taken for a
// request still waiting to be picked up.
func TestUnitHVMEvacuationAdoptsRunningJob(t *testing.T) {
	t.Parallel()
	oldPoll, oldTimeout := hvmHostPollInterval, hvmHostEvacuateTimeout
	hvmHostPollInterval, hvmHostEvacuateTimeout = 20*time.Millisecond, 2*time.Second
	t.Cleanup(func() { hvmHostPollInterval, hvmHostEvacuateTimeout = oldPoll, oldTimeout })

	var reads, requests int
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPut:
			requests++
			w.WriteHeader(http.StatusBadRequest)
		case r.URL.Path == "/api/servers/11":
			reads++
			// Running on the first read; failed from the second.
			state := `"status":"maintenancing","maintenanceMode":false`
			if reads > 1 {
				state = `"status":"provisioned","maintenanceMode":false,` +
					`"statusMessage":"Not enough capacity available to perform maintenance mode"`
			}
			_, _ = w.Write([]byte(`{"server":{"id":11,"name":"host",` + state + `}}`))
		case r.URL.Path == "/api/servers" && r.URL.Query().Get("parentServerId") != "":
			_, _ = w.Write([]byte(`{"servers":[{"id":31,"name":"web-1","parentServer":{"id":11}}],"meta":{"total":1}}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
	})
	started := time.Now()
	err := evacuateHVMHost(context.Background(), client, &hvmHost{id: 11, name: "host"}, []string{"web-1"})
	require.ErrorContains(t, err, "could not put the host into maintenance mode")
	require.ErrorContains(t, err, "Not enough capacity")
	require.Zero(t, requests, "no second maintenance request while a job runs")
	require.Less(t, time.Since(started), time.Second, "the failure must be reported at once, not at the timeout")
}

// The removal's hold is spent only by rounds that wait on a running removal
// process, one retry window each: not by time elapsed, and not per request.
// Three quick requests that find nothing running do not spend it, so a drain
// that starts late is still waited for in full; once it is spent, the retries
// fall back to the timer and are not re-armed by a request; and the report
// names the step it quotes as the newest, whosever it is.
func TestUnitHKSRemovalHoldIsTimeSpentWaiting(t *testing.T) {
	t.Parallel()
	var running atomic.Bool
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/clusters/4/history" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)

			return
		}
		status := "complete"
		if running.Load() {
			status = "running"
		}
		_, _ = w.Write([]byte(`{"processes":[{"id":1,"status":"` + status + `","startDate":"2026-12-01T09:00:00Z",
			"processType":{"code":"drainNode"}}]}`))
	})
	removal := &hksRemoval{clusterID: 4, address: netip.MustParseAddr("192.0.2.1"), serverID: 11, started: time.Now()}
	next := func() hksRemovalStep {
		step := removal.next(context.Background(), client)
		if step == hksRemovalIssue {
			removal.issued++
		}

		return step
	}
	// Three retry windows with nothing running: three requests, no hold spent.
	for i := 0; i < 3; i++ {
		require.Equal(t, hksRemovalIssue, next(), "request %d with nothing running", i+1)
	}
	require.Zero(t, removal.waited)
	// A drain starts late: it is waited for, for the whole hold.
	running.Store(true)
	windows := int(hksWorkerRemoveHold / hksWorkerRemoveRetryAfter)
	for i := 0; i < windows; i++ {
		require.Equal(t, hksRemovalWait, next(), "wait %d of %d", i+1, windows)
	}
	require.Equal(t, hksWorkerRemoveHold, removal.waited)
	// Spent: the timer takes over, and a request does not re-arm the hold.
	require.Equal(t, hksRemovalIssue, next())
	require.Equal(t, hksRemovalIssue, next())
	require.Equal(t, hksWorkerRemoveAttempts, removal.issued)
	require.Equal(t, hksRemovalGiveUp, next())
	report := removal.exhausted(context.Background(), client)
	require.Contains(t, report, "newest removal step")
	require.Contains(t, report, "drainNode (status running)")
}

// A recorded host list that does not carry a removed or renamed configured
// host under its configured address (one recorded by a release that listed
// every host under the appliance's address) cannot be planned from: the
// planned list is unknown, for both resources. An added host needs no entry.
func TestUnitPlannedHostsAllUnknownWhenUnrecorded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	entry := func(ip, name string) sshHostEntry {
		return sshHostEntry{address: netip.MustParseAddr(ip), spelling: ip, name: name, valid: true}
	}
	hosts := func(entries ...sshHostEntry) types.Set {
		set, diags := newSSHHostsSet(ctx, entries)
		require.False(t, diags.HasError(), diags)

		return set
	}
	// host2 is configured as 192.0.2.12 but recorded under 198.51.100.12.
	all, diags := newSSHHostsAllSet(ctx, []sshHostEntry{entry("192.0.2.11", "host1"), entry("198.51.100.12", "host2")})
	require.False(t, diags.HasError(), diags)
	prior := hosts(entry("192.0.2.11", "host1"), entry("192.0.2.12", "host2"))

	for name, planned := range map[string]types.Set{
		"removed": hosts(entry("192.0.2.11", "host1")),
		"renamed": hosts(entry("192.0.2.11", "host1"), entry("192.0.2.12", "second")),
	} {
		got, diags := plannedHVMHostsAll(ctx, all, prior, planned)
		require.False(t, diags.HasError(), diags)
		require.True(t, got.IsUnknown(), "%s: planned %v, want unknown", name, got)
	}
	got, diags := plannedHVMHostsAll(ctx, all, prior, hosts(entry("192.0.2.11", "host1"), entry("192.0.2.12", "host2"),
		entry("192.0.2.13", "host3")))
	require.False(t, diags.HasError(), diags)
	require.Len(t, got.Elements(), 3, "an added host is planned from any recorded list")

	strings := func(values ...string) types.Set {
		elements := make([]attr.Value, 0, len(values))
		for _, value := range values {
			elements = append(elements, types.StringValue(value))
		}

		return types.SetValueMust(types.StringType, elements)
	}
	workers, diags := plannedHKSWorkerHostsAll(ctx, strings("192.0.2.21", "198.51.100.22"),
		strings("192.0.2.21", "192.0.2.22"), strings("192.0.2.21"))
	require.False(t, diags.HasError(), diags)
	require.True(t, workers.IsUnknown(), "HKS: planned %v, want unknown", workers)
	workers, diags = plannedHKSWorkerHostsAll(ctx, strings("192.0.2.21", "198.51.100.22"),
		strings("192.0.2.21", "192.0.2.22"), strings("192.0.2.21", "192.0.2.22", "192.0.2.23"))
	require.False(t, diags.HasError(), diags)
	require.Len(t, workers.Elements(), 3, "HKS: an added worker is planned from any recorded list")
}

// A removal process is finished once the appliance has given it an end
// date or an ended status, in either spelling; until then it is under way,
// whatever its status says: the appliance writes free text there for a
// process under way (the drain's is "draining worker node").
func TestUnitHKSRemovalProcessFinished(t *testing.T) {
	t.Parallel()
	for status, finished := range map[string]bool{
		"running": false, "retrying": false, "pending": false, "queued": false, "": false,
		"draining worker node": false, "removing worker node": false,
		"complete": true, "completed": true, "failed": true, "cancelled": true, "canceled": true, "denied": true, "error": true,
	} {
		require.Equal(t, finished, hksRemovalProcess{status: status}.finished(), "status %q", status)
	}
	require.True(t, hksRemovalProcess{status: "draining worker node", ended: time.Now()}.finished(),
		"an end date finishes a process whatever its status")
	list := hksRemovalProcessList{{code: "drainNode", status: "failed"}, {code: "resize", status: "complete"}}
	require.Nil(t, list.runningFor(nil, nil), "a failed drain is not a running removal")
	list = hksRemovalProcessList{{code: "drainNode", status: "draining worker node"}}
	require.NotNil(t, list.runningFor(nil, nil), "a drain under way is")
}

// A removal process names the worker it is for in its message, which also
// tells a worker removal's resize from any other resize in the history. A
// removal does not wait on a process that names another current worker; it
// waits on its own worker's, on one that names no worker, and on one that
// names something no current worker is called, which may be its own under a
// name this provider does not recognise.
func TestUnitHKSRemovalProcessHost(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		code, message, host string
		removal             bool
	}{
		{"drainNode", "Draining worker-2", "worker-2", true},
		{"drainNode", "", "", true},
		{"drainNode", "Cordoning worker-2", "", true},
		{"resize", "Removing worker-2 from hks", "worker-2", true},
		{"resize", "Removing worker-2.example.com from my cluster", "worker-2.example.com", true},
		{"resize", "Resizing hks", "", false},
		{"resize", "", "", false},
		{"provision", "Draining worker-2", "", false},
	} {
		host, removal := hksRemovalProcessHost(tc.code, tc.message)
		require.Equal(t, tc.removal, removal, "%s %q", tc.code, tc.message)
		require.Equal(t, tc.host, host, "%s %q", tc.code, tc.message)
	}

	names, others := []string{"worker-2.example.com", "worker-2"}, []string{"worker-1", "worker-3"}
	under := "draining worker node"
	list := hksRemovalProcessList{
		{code: "drainNode", status: under, host: "worker-3"},
		{code: "resize", status: "removing worker node", host: "worker-2"},
		{code: "drainNode", status: "complete", host: ""},
	}
	require.Equal(t, "worker-2", list.runningFor(names, others).host,
		"another worker's drain is passed over for the worker's own resize")
	require.Nil(t, hksRemovalProcessList{{code: "drainNode", status: under, host: "worker-3"}}.runningFor(names, others),
		"another current worker's drain alone is not waited on")
	require.NotNil(t, hksRemovalProcessList{{code: "drainNode", status: under}}.runningFor(names, others),
		"a drain that names no worker is waited on")
	require.NotNil(t, hksRemovalProcessList{{code: "drainNode", status: under, host: "10.0.0.7"}}.runningFor(names, others),
		"a drain that names something no current worker is called is waited on")
	require.NotNil(t, hksRemovalProcessList{{code: "drainNode", status: under, host: "worker-3"}}.runningFor(nil, nil),
		"with nothing known of the workers, every removal is waited on")
	require.Equal(t, "", list.newestFor(nil, []string{"worker-2", "worker-3"}).host,
		"the newest step that is not another worker's")
}

// A removal reads the cluster's history newest first, page by page, until it
// finds a running removal process or reaches the end, so a drain beyond the
// first page is not taken for an idle cluster; a history longer than the
// pages it will read cannot be judged, and is reported rather than taken for
// idle. Once a complete read has found nothing running, the next read stops
// where that one's processes begin: one page per round on an idle cluster,
// however long its history. The give-up report reads the whole history.
func TestUnitHKSRemovalProcessesReadAllPages(t *testing.T) {
	t.Parallel()
	const pageSize = 100
	// at is the start of the process numbered n: later numbers started later.
	at := func(n int) time.Time {
		return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(n) * time.Second)
	}
	stamp := func(n int) string { return at(n).Format(time.RFC3339) }
	// filler renders count finished processes, the first numbered first and
	// the rest counting down from it.
	filler := func(first, count int) string {
		entries := make([]string, 0, count)
		for i := range count {
			entries = append(entries, fmt.Sprintf(`{"id":%d,"status":"complete","startDate":%q,"processType":{"code":"provision"}}`,
				first-i, stamp(first-i)))
		}

		return strings.Join(entries, ",")
	}
	process := func(n int, status, code string) string {
		return fmt.Sprintf(`{"id":%d,"status":%q,"startDate":%q,"processType":{"code":%q}}`, n, status, stamp(n), code)
	}
	type page struct{ body string }
	serve := func(t *testing.T, pages []page, total int) (*sdk.APIClient, *[]string) {
		t.Helper()
		var requests []string
		client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			query := r.URL.Query()
			requests = append(requests, query.Get("offset")+"/"+query.Get("sort")+"/"+query.Get("direction"))
			offset, _ := strconv.Atoi(query.Get("offset"))
			index := offset / pageSize
			body := `{"processes":[]`
			if index < len(pages) {
				body = `{"processes":[` + pages[index].body + `]`
			}
			_, _ = fmt.Fprintf(w, `%s,"meta":{"total":%d,"max":%d,"offset":%d}}`, body, total, pageSize, offset)
		})

		return client, &requests
	}
	ctx := context.Background()
	var none time.Time
	reader := &hksRemoval{clusterID: 4, names: []string{"worker-1"}, others: []string{"worker-9"}}

	// The running drain is on the second page.
	client, requests := serve(t, []page{
		{filler(300, pageSize)}, {process(200, "running", "drainNode") + "," + filler(199, 10)},
	}, pageSize+11)
	processes, newest, err := reader.processes(ctx, client, none)
	require.NoError(t, err)
	require.NotNil(t, processes.runningFor(reader.names, reader.others), "the drain on the second page is a running removal")
	require.Equal(t, []string{"0/startDate/desc", "100/startDate/desc"}, *requests)
	require.Equal(t, at(300), newest)

	// Another worker's running drain does not end the read: the worker's own,
	// on the second page, is found.
	other := `{"id":302,"status":"running","startDate":%q,"processType":{"code":"drainNode"},"message":"Draining worker-9"}`
	own := `{"id":150,"status":"running","startDate":%q,"processType":{"code":"drainNode"},"message":"Draining worker-1"}`
	client, requests = serve(t, []page{
		{fmt.Sprintf(other, stamp(302)) + "," + filler(300, pageSize-1)},
		{fmt.Sprintf(own, stamp(150)) + "," + filler(149, 10)},
	}, pageSize+11)
	processes, _, err = reader.processes(ctx, client, none)
	require.NoError(t, err)
	require.Equal(t, "worker-1", processes.runningFor(reader.names, reader.others).host)
	require.Len(t, *requests, 2)

	// A running drain on the first page ends the read there.
	client, requests = serve(t, []page{
		{process(301, "running", "drainNode") + "," + filler(300, pageSize-1)}, {filler(200, pageSize)},
	}, 2*pageSize)
	processes, _, err = reader.processes(ctx, client, none)
	require.NoError(t, err)
	require.NotNil(t, processes.runningFor(reader.names, reader.others))
	require.Len(t, *requests, 1)

	// Nothing running in a history that ends on the first page: one read, idle.
	client, requests = serve(t, []page{{filler(10, 10)}}, 10)
	processes, newest, err = reader.processes(ctx, client, none)
	require.NoError(t, err)
	require.Nil(t, processes.runningFor(reader.names, reader.others))
	require.Len(t, *requests, 1)
	require.Equal(t, at(10), newest)

	// A long idle history: the first read walks every page; a read given
	// what it saw stops at the first page, where those processes begin.
	long := []page{{filler(300, pageSize)}, {filler(200, pageSize)}, {filler(100, 50)}}
	client, requests = serve(t, long, 250)
	processes, newest, err = reader.processes(ctx, client, none)
	require.NoError(t, err)
	require.Nil(t, processes.runningFor(reader.names, reader.others))
	require.Len(t, *requests, 3)
	require.Equal(t, at(300), newest)
	client, requests = serve(t, long, 250)
	_, _, err = reader.processes(ctx, client, newest)
	require.NoError(t, err)
	require.Len(t, *requests, 1, "nothing newer than the last complete read: one page")
	// Five new processes, the newest a running drain, on top of the same
	// history: found on the first page.
	topped := []page{{process(305, "running", "drainNode") + "," + filler(304, 4) + "," + filler(300, pageSize-5)}}
	client, requests = serve(t, append(topped, long[1:]...), 255)
	processes, _, err = reader.processes(ctx, client, newest)
	require.NoError(t, err)
	require.NotNil(t, processes.runningFor(reader.names, reader.others))
	require.Len(t, *requests, 1)

	// The give-up report quotes the newest removal step however far back it
	// is: it reads the whole history, not from the watermark.
	withDrain := []page{{filler(300, pageSize)}, {process(200, "complete", "drainNode") + "," + filler(199, 10)}}
	client, requests = serve(t, withDrain, pageSize+11)
	removal := &hksRemoval{
		clusterID: 4, address: netip.MustParseAddr("192.0.2.1"), serverID: 11, started: time.Now(),
		issued: hksWorkerRemoveAttempts, historySeen: at(300),
	}
	require.Contains(t, removal.exhausted(ctx, client), "drainNode (status complete)")
	require.Len(t, *requests, 2)

	// A history longer than the pages read, with nothing running in them:
	// reported, not idle.
	endless := make([]page, hksHistoryPages+1)
	for i := range endless {
		endless[i] = page{filler((hksHistoryPages+1-i)*pageSize, pageSize)}
	}
	client, requests = serve(t, endless, (hksHistoryPages+1)*pageSize)
	_, _, err = reader.processes(ctx, client, none)
	require.ErrorContains(t, err, "cannot tell whether a removal is running")
	require.Len(t, *requests, hksHistoryPages)
}

// The removal keeps the start of the newest process of a complete, idle read
// of the history and reads no further back than it afterwards; a read that
// finds a running process, or fails, does not move it. The report of an
// exhausted removal says when the history could not be read.
func TestUnitHKSRemovalHistoryWatermark(t *testing.T) {
	t.Parallel()
	var fail, running atomic.Bool
	started := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"success":false,"msg":"forbidden"}`))

			return
		}
		status := "complete"
		if running.Load() {
			status = "running"
		}
		_, _ = fmt.Fprintf(w, `{"processes":[{"id":12,"status":"%s","startDate":%q,`+
			`"processType":{"code":"drainNode"}}]}`, status, started.Format(time.RFC3339))
	})
	removal := &hksRemoval{clusterID: 4, address: netip.MustParseAddr("192.0.2.1"), serverID: 11, started: time.Now()}
	require.Equal(t, hksRemovalIssue, removal.next(context.Background(), client))
	require.True(t, removal.historySeen.Equal(started), "an idle, complete read is remembered")
	running.Store(true)
	require.Equal(t, hksRemovalWait, removal.next(context.Background(), client))
	require.True(t, removal.historySeen.Equal(started), "a read that found a running process moves nothing")
	fail.Store(true)
	require.Equal(t, hksRemovalIssue, removal.next(context.Background(), client), "unreadable history: the timer")
	require.True(t, removal.historySeen.Equal(started))
	removal.issued = hksWorkerRemoveAttempts
	require.Equal(t, hksRemovalGiveUp, removal.next(context.Background(), client))
	require.Contains(t, removal.exhausted(context.Background(), client), "history could not be read")
}

// hostSet leaves out an element that is not known yet and keeps the known
// ones, by canonical address, with their spelling.
func TestUnitHostSetLeavesUnknownOut(t *testing.T) {
	t.Parallel()
	set := types.SetValueMust(types.StringType, []attr.Value{
		types.StringValue("192.0.2.1"), types.StringUnknown(), types.StringValue("2001:DB8::1"),
	})
	hosts, diags := hostSet(context.Background(), set)
	require.False(t, diags.HasError())
	require.Equal(t, map[netip.Addr]string{
		netip.MustParseAddr("192.0.2.1"): "192.0.2.1", netip.MustParseAddr("2001:db8::1"): "2001:DB8::1",
	}, hosts)
}
