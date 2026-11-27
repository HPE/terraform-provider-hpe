// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"os"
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
