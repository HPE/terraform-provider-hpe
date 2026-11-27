// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/require"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/errfmt"
	"github.com/HPE/terraform-provider-hpe/utils/convert"
)

// This test intentionally does NOT use resource.Test: its automatic destroy
// cleanup is inappropriate for an existing lab cluster. The proxy refuses ALL
// cluster creates/deletes, even during failure cleanup. Every apply consumes a
// saved plan verified to contain only an update to the one cluster address.
// No Terraform destroy command exists in this harness.
//
// TF_ACC_HVM_PROVIDER_DIR must hold a freshly built terraform-provider-hpe.
// Default: import and empty-plan checks only. TF_ACC_HVM_SCALE_PLAN=1 adds a
// verified, unapplied scale-down plan; TF_ACC_HVM_SDN_CHECK=1 does the same on
// an SDN-enabled cluster after confirming its SDN is settled. The separate
// explicit opt-in TF_ACC_HVM_SCALE_APPLY=1 permits removing/readding the
// nominated empty host; on an SDN-enabled cluster that waits for the SDN
// plugin to register the re-added host. With TF_ACC_HVM_SCALE_EVACUATE=1 as
// well, the nominated host must carry at least one guest, the configuration
// sets evacuate_hosts_on_removal, the barrier additionally admits maintenance
// mode on that host, and the guests are verified to survive on other hosts.
func TestAccMorpheusClusterHVMTerraformImportScaling(t *testing.T) {
	env := hvmScaleEnvOrSkip(t)
	if os.Getenv("TF_ACC") != "1" {
		t.Skip("TF_ACC must be 1")
	}
	providerDir := os.Getenv("TF_ACC_HVM_PROVIDER_DIR")
	if providerDir == "" {
		t.Skip("TF_ACC_HVM_PROVIDER_DIR must contain the provider binary under test")
	}
	defer testhelpers.RecordResult(t)
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Minute)
	defer cancel()
	client, err := testhelpers.NewClientForServer(ctx, "")
	require.NoError(t, err)
	state, _, found, diags := getClusterAsState(ctx, env.clusterID, client, ClusterModel{Id: types.Int64Value(env.clusterID)}, true)
	require.False(t, diags.HasError(), "import hydration failed: %v", diags)
	require.True(t, found)
	// Resource.Read applies schema defaults after getClusterAsState. Mirror
	// this declared default for the independently captured request baseline;
	// do not loosen the exact-body barrier to accept arbitrary config changes.
	if state.ConfigHvm.CreateUser.IsNull() {
		state.ConfigHvm.CreateUser = types.BoolValue(false)
	}
	eligible, err := hvmScalingLayout(ctx, client, state.LayoutId.ValueInt64())
	require.NoError(t, err)
	require.True(t, eligible)
	hosts, err := listHVMHosts(ctx, client, env.clusterID)
	require.NoError(t, err)
	target := findHVMHost(hosts, env.address)
	recoverOnly := os.Getenv("TF_ACC_HVM_SCALE_RECOVER") == "1"
	if target == nil && recoverOnly && os.Getenv("TF_ACC_HVM_SCALE_APPLY") == "1" {
		approvedID, err := strconv.ParseInt(os.Getenv("TF_ACC_HVM_SCALE_HOST_ID"), 10, 64)
		require.NoError(t, err)
		require.Positive(t, approvedID)
		require.NoError(t, waitForHVMHostDeleted(ctx, client, approvedID), "old host deletion must have finished before recovery")
		target = &hvmHost{id: approvedID, name: env.name, status: clusterStatusProvisioned, addresses: []netip.Addr{env.address}}
		hosts = append(hosts, *target)
	}
	require.NotNil(t, target, "test must start with the nominated host in the cluster")
	require.Equal(t, env.name, target.name, "host name must match the explicitly nominated identity")
	if os.Getenv("TF_ACC_HVM_SCALE_APPLY") == "1" {
		approvedID, err := strconv.ParseInt(os.Getenv("TF_ACC_HVM_SCALE_HOST_ID"), 10, 64)
		require.NoError(t, err, "write-enabled run needs the freshly approved server ID")
		require.Equal(t, approvedID, target.id, "host identity changed; recheck before enabling writes")
	}
	require.Greater(t, len(hosts), 1)

	// Retain evidence/state on failure for recovery, in a private directory.
	dir, err := os.MkdirTemp("", "hvm-terraform-safe-")
	require.NoError(t, err)
	t.Logf("private Terraform evidence directory: %s", dir)
	t.Cleanup(func() {
		if !t.Failed() {
			_ = os.RemoveAll(dir)
		}
	})
	var allowWrites atomic.Bool
	var deleteID atomic.Int64
	var deleteIssued atomic.Bool
	deleteID.Store(target.id)
	layout, err := fetchHKSLayout(ctx, client, state.LayoutId.ValueInt64())
	require.NoError(t, err)
	expectedRequest := buildHVMHostRequest(state, types.StringValue(env.password), layout.workerServerTypeID,
		sshHostEntry{spelling: env.spelling, name: env.name, address: env.address, valid: true})
	expectedBody, err := json.Marshal(expectedRequest)
	require.NoError(t, err)
	var expectedJSON any
	require.NoError(t, json.Unmarshal(expectedBody, &expectedJSON))
	upstream, err := url.Parse(os.Getenv("TF_VAR_testacc_morpheus_url"))
	require.NoError(t, err)
	//nolint:gosec // G704: explicitly selected lab URL; writes pass the safety barrier.
	reverse := httputil.NewSingleHostReverseProxy(upstream)
	reverse.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} //nolint:gosec // isolated lab test
	evacuate := os.Getenv("TF_ACC_HVM_SCALE_EVACUATE") == "1"
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowHVMTestRequest(r, env.clusterID, deleteID.Load(), env.spelling, allowWrites.Load(), evacuate) {
			t.Logf("Safety barrier rejected %s %s", r.Method, r.URL.Path)
			http.Error(w, "live-test safety barrier refused request", http.StatusForbidden)

			return
		}
		if r.Method == http.MethodPost {
			raw, err := readHVMTestBody(r)
			var actual any
			if err != nil || json.Unmarshal(raw, &actual) != nil || !reflect.DeepEqual(actual, expectedJSON) {
				t.Logf("Safety barrier: add body differs at %v", hvmJSONDiffPaths(expectedJSON, actual, ""))
				http.Error(w, "live-test add body differs from approved fixture", http.StatusForbidden)

				return
			}
		}
		if r.Method == http.MethodDelete {
			deleteIssued.Store(true)
		}
		reverse.ServeHTTP(w, r)
	}))
	defer gate.Close()

	cliConfig := filepath.Join(dir, "terraform.rc")
	//nolint:gosec // G703: fixed filename in os.MkdirTemp's private directory, not a user path.
	require.NoError(t, os.WriteFile(cliConfig, []byte(fmt.Sprintf(
		"provider_installation { dev_overrides { \"HPE/hpe\" = %q } direct {} }\n", providerDir)), 0o600))
	runContext := ctx
	tf := func(args ...string) ([]byte, error) {
		//nolint:gosec // G204: fixed executable and test-owned arguments; no shell or credential arguments.
		cmd := exec.CommandContext(runContext, "terraform", append([]string{"-chdir=" + dir}, args...)...)
		cmd.Env = append(os.Environ(), "TF_CLI_CONFIG_FILE="+cliConfig, "TF_INPUT=0", "TF_LOG=OFF", "TF_LOG_PATH=",
			"TF_VAR_api_token="+os.Getenv("TF_VAR_testacc_morpheus_access_token"), "TF_VAR_host_password="+env.password)
		out, err := cmd.CombinedOutput()
		// Do not print provider/API output: retain privately, possibly sensitive.
		file, fileErr := os.OpenFile(filepath.Join(dir, "terraform.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if fileErr == nil {
			_, _ = file.Write(out)
			_ = file.Close()
		}

		return out, err
	}
	serverObject, sd := state.Server.ToObjectValue(ctx)
	require.False(t, sd.HasError())
	server := map[string]any{}
	for name, value := range serverObject.Attributes() {
		if name == "ssh_hosts" || name == "ssh_hosts_all" || value.IsNull() {
			continue
		}
		converted, err := convert.ValueToAny(ctx, value)
		require.NoError(t, err)
		server[name] = converted
	}
	configObject, cd := state.ConfigHvm.ToObjectValue(ctx)
	require.False(t, cd.HasError())
	config, err := convert.ValueToAny(ctx, configObject)
	require.NoError(t, err)
	resourceConfig := map[string]any{
		"name": state.Name.ValueString(), "cloud_id": state.CloudId.ValueInt64(), "group_id": state.GroupId.ValueInt64(),
		"layout_id": state.LayoutId.ValueInt64(), "config_hvm": config, "server": server,
		"lifecycle": map[string]any{"prevent_destroy": true},
	}
	if !state.Labels.IsNull() {
		resourceConfig["labels"], err = convert.ValueToAny(ctx, state.Labels)
		require.NoError(t, err)
	}
	if !state.Description.IsNull() {
		resourceConfig["description"] = state.Description.ValueString()
	}
	if !state.HostProfileId.IsNull() {
		resourceConfig["host_profile_id"] = state.HostProfileId.ValueInt64()
	}
	// The import and its empty plan use the cluster as it is; the setting is
	// introduced with the host removal (a provider-side setting, no appliance
	// write), so the apply that removes the host also records it.
	evacuateConfigured := false
	writeConfig := func(includeTarget bool) error {
		entries := []map[string]any{}
		for _, host := range hosts {
			if host.id == target.id && !includeTarget {
				continue
			}
			entries = append(entries, map[string]any{"ip": host.addresses[0].String(), "name": host.name})
		}
		server["ssh_hosts"] = entries
		server["ssh_password_wo"] = "${var.host_password}"
		if evacuateConfigured {
			resourceConfig["evacuate_hosts_on_removal"] = true
		}
		configuration := map[string]any{
			"terraform": map[string]any{"required_providers": map[string]any{"hpe": map[string]any{"source": "HPE/hpe"}}},
			"variable": map[string]any{
				"api_token":     map[string]any{"type": "string", "sensitive": true},
				"host_password": map[string]any{"type": "string", "sensitive": true},
			},
			//nolint:gosec // G101: Terraform variable reference, not a credential literal.
			"provider": map[string]any{"hpe": map[string]any{"morpheus": map[string]any{
				"url": gate.URL, "access_token": "${var.api_token}", "insecure": true,
			}}},
			"resource": map[string]any{"hpe_morpheus_cluster": map[string]any{"existing": resourceConfig}},
		}
		encoded, err := json.MarshalIndent(configuration, "", "  ")
		if err != nil {
			return err
		}

		return os.WriteFile(filepath.Join(dir, "main.tf.json"), encoded, 0o600)
	}
	plan := func(wantUpdate bool) error {
		if _, err := tf("plan", "-no-color", "-out=checked.tfplan"); err != nil {
			return fmt.Errorf("Terraform plan failed; inspect private log")
		}
		out, err := tf("show", "-json", "checked.tfplan")
		if err != nil {
			return err
		}

		return verifyHVMLivePlan(out, wantUpdate)
	}
	require.NoError(t, writeConfig(!recoverOnly))
	_, err = tf("import", "-no-color", "hpe_morpheus_cluster.existing", fmt.Sprint(env.clusterID))
	require.NoError(t, err, "import failed; see private log")
	require.NoError(t, plan(false), "import must give an empty plan before mutation is permitted")
	t.Log("Terraform import and unchanged plan passed (writes blocked)")
	if os.Getenv("TF_ACC_HVM_SDN_CHECK") == "1" {
		// On an SDN-enabled cluster a membership change plans only while the
		// cluster's SDN is settled: no plugin operation in progress and every
		// member registered with the controller. Read-only: the plan is
		// verified, never applied.
		require.False(t, allowWrites.Load())
		association, err := checkHVMSDNQuiescent(ctx, client, env.clusterID)
		require.NoError(t, err, "the cluster's SDN must be settled for the check")
		require.True(t, association.enabled(), "TF_ACC_HVM_SDN_CHECK needs an SDN-enabled cluster")
		for _, host := range hosts {
			state, name, _, err := getHVMHostSDN(ctx, client, host.id)
			require.NoError(t, err)
			require.True(t, state.registeredWith(association.networkServerID), "host %d (%s) is not registered", host.id, name)
			t.Logf("host %d (%s) registered with SDN controller %s, VTEP %s", host.id, name, association.networkServerID, state.vtepIP)
		}
		require.NoError(t, writeConfig(false))
		require.NoError(t, plan(true))
		t.Log("SDN-enabled cluster settled; host-only scale-down plan accepted; all appliance writes remained blocked")

		return
	}
	if os.Getenv("TF_ACC_HVM_SCALE_APPLY") != "1" {
		if os.Getenv("TF_ACC_HVM_SCALE_PLAN") == "1" {
			require.NoError(t, requireHVMRemovalVisibility(ctx, client))
			children, err := hvmHostVMs(ctx, client, target.id)
			require.NoError(t, err)
			require.Empty(t, children)
			require.NoError(t, writeConfig(false))
			require.NoError(t, plan(true))
			t.Log("Host-only scale-down plan validated; all writes still blocked")
		}

		return
	}
	require.NoError(t, requireHVMRemovalVisibility(ctx, client))
	children, err := hvmHostVMs(ctx, client, target.id)
	require.NoError(t, err)
	var guests []sdk.ListHosts200ResponseAllOfServersInner
	if evacuate {
		require.NotEmpty(t, children, "TF_ACC_HVM_SCALE_EVACUATE needs at least one guest on the nominated host")
		guests, err = fetchHVMInventory(ctx, client, 0, target.id)
		require.NoError(t, err)
		t.Logf("host %d carries %d guest(s) to evacuate: %s", target.id, len(children), strings.Join(children, ", "))
	} else {
		require.Empty(t, children, "refusing live round trip while host has VM children")
	}
	allowWrites.Store(true)
	// Register restoration before the first mutation. It never deletes the
	// cluster; restore original config and apply only a verified update plan.
	defer func() {
		recoveryCtx, cancelRecovery := context.WithTimeout(context.Background(), 60*time.Minute)
		defer cancelRecovery()
		runContext = recoveryCtx
		if deleteIssued.Load() {
			if err := waitForHVMHostDeleted(recoveryCtx, client, target.id); err != nil {
				t.Errorf("old host deletion has not settled; refusing an ambiguous recovery at %s", dir)

				return
			}
		}
		if err := writeConfig(true); err != nil {
			t.Errorf("cannot restore test config")

			return
		}
		if err := plan(true); err != nil {
			t.Errorf("recovery plan failed; preserve state at %s", dir)

			return
		}
		if _, err := tf("apply", "-no-color", "checked.tfplan"); err != nil {
			t.Errorf("recovery apply failed; preserve state at %s", dir)
		}
		if err := verifyHVMRestoration(recoveryCtx, client, env.clusterID, hosts, env.address); err != nil {
			t.Errorf("lab restoration not verified: %s; preserve state at %s", err, dir)
		}
	}()
	if !recoverOnly {
		evacuateConfigured = evacuate
		require.NoError(t, writeConfig(false))
		require.NoError(t, plan(true))
		_, err = tf("apply", "-no-color", "checked.tfplan")
		require.NoError(t, err, "scale-down failed; recovery will be attempted")
		t.Log("Terraform scale-down applied without replacing cluster")
		for _, guest := range guests {
			// Every guest the host carried must still exist, on another host.
			moved, hresp, err := client.HostsAPI.GetHost(ctx, sdk.GetHostIdParameter{Int64: guest.Id}).Execute()
			require.NoError(t, errfmt.CheckResponse(err, hresp), "guest %d must survive the evacuation", *guest.Id)
			require.NotNil(t, moved.Server.ParentServer, "guest %d must have a host", *guest.Id)
			require.NotNil(t, moved.Server.ParentServer.Id, "guest %d must have a host", *guest.Id)
			require.NotEqual(t, target.id, *moved.Server.ParentServer.Id, "guest %d must have left the removed host", *guest.Id)
			t.Logf("guest %d (%s) evacuated to host %d", *guest.Id, *moved.Server.Name, *moved.Server.ParentServer.Id)
		}
	}
	require.NoError(t, writeConfig(true))
	require.NoError(t, plan(true))
	_, err = tf("apply", "-no-color", "checked.tfplan")
	require.NoError(t, err, "scale-up failed; recovery will be attempted")
	require.NoError(t, plan(false))
	t.Log("Terraform scale-up and final empty plan passed")
}

// Reads are unrestricted; writes are limited to a cluster update, the
// nominated host's removal and its re-add, and, when evacuating, maintenance
// mode on that host with powered-off guests moved. Cluster create/delete
// never pass.
func allowHVMTestRequest(r *http.Request, clusterID, hostID int64, address string, writes, evacuate bool) bool {
	if r.Method == http.MethodGet {
		return true
	}
	if !writes {
		return false
	}
	clusterPath := fmt.Sprintf("/api/clusters/%d", clusterID)
	if evacuate && r.Method == http.MethodPut && r.URL.Path == fmt.Sprintf("/api/servers/%d/maintenance", hostID) {
		var body struct {
			Server struct {
				MovePoweredOff *bool `json:"movePoweredOff"`
			} `json:"server"`
		}
		raw, err := readHVMTestBody(r)
		if err != nil || json.Unmarshal(raw, &body) != nil {
			return false
		}

		return len(r.URL.Query()) == 0 && body.Server.MovePoweredOff != nil && *body.Server.MovePoweredOff
	}
	if r.Method == http.MethodDelete && r.URL.Path == fmt.Sprintf("/api/servers/%d", hostID) {
		query := r.URL.Query()

		return r.ContentLength == 0 && len(query) == 4 && query.Get("removeResources") == "false" &&
			query.Get("removeInstances") == "false" && query.Get("preserveVolumes") == "true" &&
			query.Get("releaseFloatingIps") == "false"
	}
	if r.Method == http.MethodPost && r.URL.Path == clusterPath+"/servers" {
		var body struct {
			Server struct {
				SshHost    string `json:"sshHost"`
				Name       string `json:"name"`
				Hostname   string `json:"hostname"`
				NodeCount  int64  `json:"nodeCount"`
				ServerType struct {
					ID int64 `json:"id"`
				} `json:"serverType"`
			} `json:"server"`
		}
		// Buffer and restore for ReverseProxy; limit accidental/hostile bodies.
		raw, err := readHVMTestBody(r)
		if err != nil || json.Unmarshal(raw, &body) != nil {
			return false
		}

		return body.Server.SshHost == address && body.Server.Name != "" && body.Server.Hostname == body.Server.Name &&
			body.Server.NodeCount == 1 && body.Server.ServerType.ID > 0
	}

	return false
}

func verifyHVMLivePlan(raw []byte, wantUpdate bool) error {
	var plan struct {
		ResourceChanges []struct {
			Address string `json:"address"`
			Change  struct {
				Actions []string       `json:"actions"`
				Before  map[string]any `json:"before"`
				After   map[string]any `json:"after"`
			} `json:"change"`
		} `json:"resource_changes"`
	}
	if err := json.Unmarshal(raw, &plan); err != nil {
		return err
	}
	if len(plan.ResourceChanges) != 1 {
		return fmt.Errorf("live plan must identify exactly one existing cluster")
	}
	for _, change := range plan.ResourceChanges {
		if change.Address != "hpe_morpheus_cluster.existing" {
			return fmt.Errorf("unexpected resource in live plan")
		}
		if slices.Equal(change.Change.Actions, []string{"no-op"}) {
			continue
		}
		if !wantUpdate || !slices.Equal(change.Change.Actions, []string{"update"}) {
			return fmt.Errorf("unsafe or unexpected Terraform action: %s", strings.Join(change.Change.Actions, ","))
		}
		for _, value := range []map[string]any{change.Change.Before, change.Change.After} {
			if value == nil {
				return fmt.Errorf("live plan is missing prior or planned state")
			}
			delete(value, "write_only_revision")
			delete(value, "service_url")
			// Provider-side settings: recorded in state, never sent to the appliance.
			delete(value, "evacuate_hosts_on_removal")
			delete(value, "remove_unmanaged_nodes")
			server, ok := value["server"].(map[string]any)
			if !ok {
				return fmt.Errorf("live plan cannot remove the server block")
			}
			delete(server, "ssh_hosts")
			delete(server, "ssh_hosts_all")
		}
		if !reflect.DeepEqual(hvmPlanComparable(change.Change.Before), hvmPlanComparable(change.Change.After)) {
			return fmt.Errorf("live plan changes settings other than host membership")
		}
	}

	return nil
}

// Terraform may omit null attributes from the planned JSON while retaining
// them in prior state (including older schema fields). Absence and null are
// equivalent here; no non-null value or unknown bootstrap value is ignored.
func hvmPlanComparable(value any) any {
	if object, ok := value.(map[string]any); ok {
		result := map[string]any{}
		for key, item := range object {
			if item != nil {
				result[key] = hvmPlanComparable(item)
			}
		}

		return result
	}

	return value
}

// Log only differing field paths, never credential-bearing body values.
func hvmJSONDiffPaths(expected, actual any, prefix string) []string {
	e, eok := expected.(map[string]any)
	a, aok := actual.(map[string]any)
	if eok && aok {
		keys := map[string]bool{}
		for key := range e {
			keys[key] = true
		}
		for key := range a {
			keys[key] = true
		}
		var paths []string
		for key := range keys {
			paths = append(paths, hvmJSONDiffPaths(e[key], a[key], prefix+"."+key)...)
		}

		return paths
	}
	if !reflect.DeepEqual(expected, actual) {
		return []string{prefix}
	}

	return nil
}

func readHVMTestBody(r *http.Request) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(data))

	return data, nil
}

func verifyHVMRestoration(ctx context.Context, client *sdk.APIClient, clusterID int64, before []hvmHost, address netip.Addr) error {
	current, err := listHVMHosts(ctx, client, clusterID)
	if err != nil {
		return err
	}
	if len(current) != len(before) {
		return fmt.Errorf("cluster membership count differs from the original")
	}
	for _, original := range before {
		restored := findHVMHost(current, original.addresses[0])
		if restored == nil || restored.name != original.name {
			return fmt.Errorf("original host membership was not restored")
		}
		if !slices.Contains(original.addresses, address) && restored.id != original.id {
			return fmt.Errorf("an unrelated host identity changed")
		}
		if err := hvmHostReady(restored); err != nil {
			return fmt.Errorf("host %d is not ready after recovery", restored.id)
		}
	}

	return nil
}
