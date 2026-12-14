// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/cenkalti/backoff/v5"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/require"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
)

func TestUnitHKSExampleTemplates(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		overrides map[string]string
		wantLB    bool
		wantImage string
	}{
		{name: "standard", wantImage: "false"},
		{
			name: "Hybrid",
			overrides: map[string]string{
				"LayoutId": "325", "ImageServerEnabled": "true",
			},
			wantImage: "true",
		},
		{
			name: "Hybrid HA",
			overrides: map[string]string{
				"LayoutId": "146", "MasterHosts": `"192.0.2.11", "192.0.2.12", "192.0.2.13"`,
				"VipAddress": "192.0.2.10", "VipPoolId": "1", "ImageServerEnabled": "true",
			},
			wantLB: true, wantImage: "true",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, err := RenderClusterHKSConfig(t, tc.overrides)
			require.NoError(t, err)
			require.NotContains(t, config, "<no value>")

			_, diags := hclsyntax.ParseConfig([]byte(config), "example.tf", hcl.InitialPos)
			require.False(t, diags.HasErrors(), "%s", diags.Error())
			require.Contains(t, config, "image_server_enabled = "+tc.wantImage)
			if tc.wantLB {
				require.Contains(t, config, "load_balancer = {")
				require.Contains(t, config, "cluster_repo_account_id = null")
				require.Contains(t, config, "load_balancer_id = null")
			} else {
				require.NotContains(t, config, "load_balancer = {")
			}
		})
	}
}

// The four kinds of HKS Manual layout, as Morpheus returns them (testdata/).
const (
	layoutSingle   = "single"    // 1 master, no load balancer, no image server
	layoutHA       = "ha"        // 3 masters, no load balancer, no image server
	layoutHybrid   = "hybrid"    // 1 master, no load balancer, image server
	layoutHybridHA = "hybrid_ha" // 3 masters, load balancer, image server
)

func loadHKSLayout(t *testing.T, kind string) hksLayout {
	t.Helper()

	data, err := os.ReadFile(filepath.Join("testdata", "hks_layout_"+kind+".json"))
	require.NoError(t, err)

	var resp sdk.GetClusterLayout200Response
	require.NoError(t, json.Unmarshal(data, &resp))

	return hksLayoutFromAPI(resp.Layout)
}

func TestUnitHKSLayoutFromAPI(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		kind string
		want hksLayout
	}{
		{layoutSingle, hksLayout{
			name: "HKS Kubernetes 1.35 Cluster on Ubuntu 24.04", groupType: "kubernetes-cluster",
			provisionType: "manual", masters: 1, mastersFixed: true, workers: 3, workerServerTypeID: 60,
		}},
		{layoutHA, hksLayout{
			name: "HKS Kubernetes 1.35 HA Cluster on Ubuntu 24.04", groupType: "kubernetes-cluster",
			provisionType: "manual", masters: 3, mastersFixed: true, workers: 3, workerServerTypeID: 60,
		}},
		{layoutHybrid, hksLayout{
			name: "HKS Kubernetes 1.35 Hybrid Cluster on Ubuntu 24.04", groupType: "kubernetes-cluster",
			provisionType: "manual", masters: 1, mastersFixed: true, workers: 1, workerServerTypeID: 60,
			offlineSupported: true,
		}},
		{layoutHybridHA, hksLayout{
			name: "HKS Kubernetes 1.35 Hybrid HA Cluster on Ubuntu 24.04", groupType: "kubernetes-cluster",
			provisionType: "manual", masters: 3, mastersFixed: true, workers: 1, workerServerTypeID: 60,
			offlineSupported: true, takesLoadBalancer: true,
		}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			require.Equal(t, tc.want, loadHKSLayout(t, tc.kind))
		})
	}
}

func TestUnitHKSLayoutValidation(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	masters := func(n int) []string { return []string{"10.0.0.11", "10.0.0.12", "10.0.0.13", "10.0.0.14"}[:n] }
	vmLayout := hksLayout{name: "HKS on HVM", groupType: "kubernetes-cluster", provisionType: "kvm"}
	hvmLayout := hksLayout{name: "HVM 1.3 Cluster", groupType: "mvm-cluster", provisionType: "manual"}

	for _, tc := range []struct {
		name        string
		layout      hksLayout
		masters     int
		workers     []string
		lb          bool
		imageServer bool
		want        string
	}{
		{name: "single", layout: loadHKSLayout(t, layoutSingle), masters: 1, workers: []string{"10.0.0.21", "10.0.0.22", "10.0.0.23"}},
		{name: "HA", layout: loadHKSLayout(t, layoutHA), masters: 3, workers: []string{"10.0.0.21", "10.0.0.22", "10.0.0.23"}},
		{name: "Hybrid", layout: loadHKSLayout(t, layoutHybrid), masters: 1, workers: []string{"10.0.0.21"}, imageServer: true},
		{
			// Morpheus creates a cluster with the layout's worker count and
			// does not remove a worker below it.
			name: "single with one worker", layout: loadHKSLayout(t, layoutSingle), masters: 1,
			workers: []string{"10.0.0.21"}, want: "at least 3 worker host(s)",
		},
		{
			name: "Hybrid with no workers", layout: loadHKSLayout(t, layoutHybrid), masters: 1,
			workers: nil, imageServer: true, want: "at least 1 worker host(s)",
		},
		{
			name: "Hybrid HA", layout: loadHKSLayout(t, layoutHybridHA), masters: 3,
			workers: []string{"10.0.0.21", "10.0.0.22"}, lb: true, imageServer: true,
		},
		{
			name: "single with two masters", layout: loadHKSLayout(t, layoutSingle), masters: 2,
			workers: []string{"10.0.0.21"}, want: "exactly 1 master",
		},
		{
			name: "HA with two masters", layout: loadHKSLayout(t, layoutHA), masters: 2,
			workers: []string{"10.0.0.21"}, want: "exactly 3 master",
		},
		{
			name: "Hybrid HA with four masters", layout: loadHKSLayout(t, layoutHybridHA), masters: 4,
			workers: []string{"10.0.0.21"}, lb: true, want: "exactly 3 master",
		},
		{
			name: "Hybrid HA without load balancer", layout: loadHKSLayout(t, layoutHybridHA), masters: 3,
			workers: []string{"10.0.0.21"}, want: "Missing API load balancer",
		},
		{
			// The standard HA layout has three masters but takes no load balancer.
			name: "HA with load balancer", layout: loadHKSLayout(t, layoutHA), masters: 3,
			workers: []string{"10.0.0.21"}, lb: true, want: "takes no API load balancer",
		},
		{
			name: "Hybrid with load balancer", layout: loadHKSLayout(t, layoutHybrid), masters: 1,
			workers: []string{"10.0.0.21"}, lb: true, want: "takes no API load balancer",
		},
		{
			name: "single with image server", layout: loadHKSLayout(t, layoutSingle), masters: 1,
			workers: []string{"10.0.0.21"}, imageServer: true, want: "does not support an image server",
		},
		{
			name: "HA with image server", layout: loadHKSLayout(t, layoutHA), masters: 3,
			workers: []string{"10.0.0.21"}, imageServer: true, want: "does not support an image server",
		},
		{
			name: "HVM layout", layout: hvmLayout, masters: 1,
			workers: []string{"10.0.0.21"}, want: "not an HKS layout",
		},
		{
			name: "VM-provisioning layout", layout: vmLayout, masters: 1,
			workers: []string{"10.0.0.21"}, want: "not a Manual layout",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lb *HKSLoadBalancerModel
			if tc.lb {
				lb = testLoadBalancer()
			}
			value := testHKSConfig(t, masters(tc.masters), tc.workers, lb)
			config, diags := decodeHKSConfig(ctx, hksConfigValue(t, value))
			require.False(t, diags.HasError())
			config.ImageServerEnabled = types.BoolValue(tc.imageServer)

			diags = validateHKSLayout(ctx, tc.layout, config)
			if tc.want == "" {
				require.False(t, diags.HasError(), "%v", diags)

				return
			}
			require.True(t, diags.HasError())
			require.Contains(t, diags.Errors()[0].Summary()+" "+diags.Errors()[0].Detail(), tc.want)
		})
	}
}

func TestUnitHKSLayoutValidationDefersUnknownValues(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	attrs := hksConfigType().AttrTypes
	config := HKSConfigModel{
		ImageServerEnabled: types.BoolValue(false),
		LoadBalancer:       types.ObjectUnknown(attrs["load_balancer"].(types.ObjectType).AttrTypes),
		Manual: hksObject(t, attrs["manual"], HKSManualModel{
			MasterHosts:    types.SetUnknown(types.StringType),
			WorkerHosts:    types.SetUnknown(types.StringType),
			WorkerHostsAll: types.SetUnknown(types.StringType),
		}),
	}

	diags := validateHKSLayout(ctx, loadHKSLayout(t, layoutHybridHA), config)
	require.False(t, diags.HasError(), "%v", diags)
}

func TestUnitHKSCreateReadiness(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		status    string
		complete  bool
		nodes     int
		workers   string
		wantError string
		permanent bool
	}{
		{name: "initial ok without nodes", status: "ok", wantError: "waiting for node provisioning"},
		{name: "complete without nodes", status: "ok", complete: true, wantError: "waiting for node provisioning"},
		{name: "provisioning with nodes", status: "provisioning", nodes: 2, wantError: "status is provisioning"},
		{name: "missing worker", status: "ok", complete: true, nodes: 2, workers: `[]`, wantError: "not yet registered"},
		{
			name: "pending worker", status: "ok", complete: true, nodes: 2,
			workers: `[{"sshHost":"10.0.0.21","status":"provisioning"}]`, wantError: "not ready",
		},
		{
			name: "failed worker", status: "ok", complete: true, nodes: 2,
			workers: `[{"sshHost":"10.0.0.21","status":"failed"}]`, wantError: "reached status failed", permanent: true,
		},
		{name: "cluster error", status: "error", wantError: "No kube masters found", permanent: true},
		{
			name: "ready", status: "ok", complete: true, nodes: 2,
			workers: `[{"sshHost":"10.0.0.21","status":"provisioned"}]`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := testClient(t, func(w http.ResponseWriter, req *http.Request) {
				require.Equal(t, "/api/clusters/42/workers", req.URL.Path)
				_, _ = w.Write([]byte(`{"workers":` + tc.workers + `}`))
			})

			message := "No kube masters found"
			cluster := &sdk.GetCluster200ResponseCluster{
				Status: &tc.status, ProvisionComplete: &tc.complete,
				Servers:       make([]sdk.GetCluster200ResponseClusterServersInner, tc.nodes),
				StatusMessage: *sdk.NewNullableString(&message),
			}

			err := checkHKSCreateReady(context.Background(), client, 42, testHKSPlan(t, false), cluster)
			if tc.wantError == "" {
				require.NoError(t, err)

				return
			}
			require.ErrorContains(t, err, tc.wantError)

			var permanent *backoff.PermanentError
			require.Equal(t, tc.permanent, errors.As(err, &permanent))
		})
	}
}

func TestUnitHKSServicePlanValidation(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		body      string
		wantError bool
	}{
		{name: "manual", body: `{"servicePlan":{"provisionType":{"code":"manual"}}}`},
		{name: "workflow", body: `{"servicePlan":{"provisionType":{"code":"workflow"}}}`, wantError: true},
		{name: "missing plan", body: `{}`, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			})

			diags := validateHKSServicePlan(context.Background(), client, testHKSPlan(t, false).Server)
			require.Equal(t, tc.wantError, diags.HasError(), "%v", diags)
		})
	}
}

func TestUnitHKSWorkersDecodeApplianceResponse(t *testing.T) {
	t.Parallel()

	// Morpheus returns serverOs as an object, as the generated worker model
	// now declares it.
	client := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"workers":[{
		  "id":64,"name":"hks-worker-1","sshHost":"10.235.48.139",
		  "internalIp":"10.235.48.139","externalIp":"10.235.48.139",
		  "status":"provisioned","statusMessage":null,"coresPerSocket":1,
		  "serverOs":{"id":18,"code":"ubuntu.24.04.64","name":"ubuntu 24.04 64-bit"}
		}]}`))
	})

	workers, err := listHKSWorkers(context.Background(), client, 8)
	require.NoError(t, err)
	require.Len(t, workers, 1)
	require.Equal(t, "provisioned", *workers[0].Status)

	managed, all, unmanaged, ok := readHKSWorkerHosts(context.Background(), client, 8, testHosts("10.235.48.139"), false)
	require.True(t, ok)
	require.True(t, managed.Equal(testHosts("10.235.48.139")))
	require.True(t, all.Equal(testHosts("10.235.48.139")))
	require.Empty(t, unmanaged)
}

func TestUnitHKSWorkersIgnoreErrorResponse(t *testing.T) {
	t.Parallel()

	client := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"workers":[{"id":64,"status":"provisioned","serverOs":{"id":18}}]}`))
	})

	_, err := listHKSWorkers(context.Background(), client, 8)
	require.Error(t, err)
}

func TestUnitHKSCreatePayloadHybridHA(t *testing.T) {
	t.Parallel()

	req := buildTestHKSRequest(t, testHKSPlan(t, true), loadHKSLayout(t, layoutHybridHA))

	data, err := json.Marshal(req.Cluster.Server)
	require.NoError(t, err)
	require.JSONEq(t, `{
	  "name": null, "plan": {"id": 4},
	  "config": {"podCidr": "172.20.0.0/16", "serviceCidr": "172.30.0.0/16",
	             "createUser": null, "defaultRepoAccount": 8, "imageServer": "on"},
	  "networkInterfaces": null, "securityGroups": [], "visibility": "private",
	  "sshMasterHosts": "10.0.0.11,10.0.0.12,10.0.0.13", "sshWorkerHosts": "10.0.0.21",
	  "sshUsername": "ubuntu", "sshPort": 22, "sshKeyPair": {"id": 5},
	  "lvmEnabled": "off", "dataDevice": "/dev/sdb", "softwareRaid": false,
	  "network": {"name": "eth0"}, "networkDomain": null, "hostname": null
	}`, string(data))

	// The API load balancer goes in the typed lbInstances: the ids and the
	// pool are integers, the flags booleans. vipPort is the virtual server's
	// port (Morpheus reads no other field for it); port is the entry's key.
	data, err = json.Marshal(req.Cluster.LbInstances)
	require.NoError(t, err)
	require.JSONEq(t, `[{
	  "vipPort":6443,"port":6443,"backendPort":6443,"enabled":true,"loadBalancerId":-4,
	  "externalAddress":false,
	  "vipShared":false,"vipProtocol":"tcp","instanceId":-1,"vipPool":7
	}]`, string(data))
}

func TestUnitHKSCreatePayloadWithoutImageServer(t *testing.T) {
	t.Parallel()

	// Layouts without offline support never receive imageServer.
	plan := testHKSPlan(t, false)
	plan.ConfigHks = hksConfigValue(t, testHKSConfig(t, []string{"10.0.0.11"}, []string{"10.0.0.21"}, nil))
	req := buildTestHKSRequest(t, plan, loadHKSLayout(t, layoutSingle))

	data, err := json.Marshal(req.Cluster.Server.Config)
	require.NoError(t, err)
	require.JSONEq(t, `{"podCidr":"172.20.0.0/16","serviceCidr":"172.30.0.0/16",
	  "createUser":null,"defaultRepoAccount":8}`, string(data))
	require.Empty(t, req.Cluster.AdditionalProperties)
}

func TestUnitHKSCreatePayloadKeepsServerSettings(t *testing.T) {
	t.Parallel()

	plan := testHKSPlan(t, false)
	plan.Server = testServer(t, map[string]attr.Value{
		"service_plan_id":          types.Int64Value(4),
		"ssh_username":             types.StringValue("ubuntu"),
		"ssh_key_pair_id":          types.Int64Value(5),
		"name":                     types.StringValue("custom-node"),
		"hostname":                 types.StringValue("custom-host"),
		"network_domain":           types.StringValue("example.com"),
		"ssh_port":                 types.Int64Value(2222),
		"data_device":              types.StringValue("/dev/vdb"),
		"management_net_interface": types.StringValue("ens192"),
		"lvm_enabled":              types.BoolValue(true),
		"software_raid_enabled":    types.BoolValue(true),
		"security_groups":          testHosts("sg-1"),
	})

	server := buildTestHKSRequest(t, plan, loadHKSLayout(t, layoutHybrid)).Cluster.Server
	require.Equal(t, "10.0.0.11", *server.SshMasterHosts)
	require.Equal(t, "custom-node", server.Name)
	require.Equal(t, "custom-host", *server.Hostname.Get())
	require.Equal(t, "example.com", *server.NetworkDomain.Get())
	require.Equal(t, int64(2222), *server.SshPort)
	require.Equal(t, "/dev/vdb", *server.DataDevice)
	require.Equal(t, "ens192", server.Network.Name)
	require.Equal(t, "on", *server.LvmEnabled)
	require.True(t, *server.SoftwareRaid)
	require.Equal(t, []string{"sg-1"}, server.SecurityGroups)

	state, diags := buildReadClusterServer(context.Background(), plan)
	require.False(t, diags.HasError(), "%v", diags)
	require.True(t, state.Equal(plan.Server), "read must keep the server settings")
}

func TestUnitHKSLoadBalancerObjectID(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	lb := testLoadBalancer()
	lb.LoadBalancerId = types.Int64Value(1)
	value := hksObject(t, hksConfigType().AttrTypes["load_balancer"], lb)

	cluster := &sdk.AddClusterRequestCluster{AdditionalProperties: map[string]any{"existing": true}}
	require.False(t, buildHKSLoadBalancer(ctx, value, cluster).HasError())

	data, err := json.Marshal(cluster.LbInstances)
	require.NoError(t, err)
	// loadBalancerId is the object; the type is not sent, Morpheus does not read it.
	require.Contains(t, string(data), `"loadBalancerId":1`)
	require.NotContains(t, string(data), `"loadBalancer":`)
	require.Contains(t, string(data), `"vipPort":6443`)
	require.Equal(t, true, cluster.AdditionalProperties["existing"])

	for _, empty := range []types.Object{
		types.ObjectNull(value.AttributeTypes(ctx)),
		types.ObjectUnknown(value.AttributeTypes(ctx)),
	} {
		cluster := &sdk.AddClusterRequestCluster{}
		require.False(t, buildHKSLoadBalancer(ctx, empty, cluster).HasError())
		require.Empty(t, cluster.AdditionalProperties)
	}
}

func TestUnitHKSServerConfig(t *testing.T) {
	t.Parallel()

	config := HKSConfigModel{
		PodCidr:            types.StringValue("172.20.0.0/16"),
		ServiceCidr:        types.StringValue("172.30.0.0/16"),
		ImageServerEnabled: types.BoolValue(false),
	}

	data, err := json.Marshal(buildHKSServerConfig(config, loadHKSLayout(t, layoutHybrid)))
	require.NoError(t, err)
	require.JSONEq(t, `{"podCidr":"172.20.0.0/16","serviceCidr":"172.30.0.0/16",
	  "createUser":null,"imageServer":"off"}`, string(data))

	config.CreateUser = types.BoolValue(false)
	config.ClusterRepoAccountId = types.Int64Value(8)
	data, err = json.Marshal(buildHKSServerConfig(config, loadHKSLayout(t, layoutSingle)))
	require.NoError(t, err)
	require.JSONEq(t, `{"podCidr":"172.20.0.0/16","serviceCidr":"172.30.0.0/16",
	  "createUser":false,"defaultRepoAccount":8}`, string(data))
}

func TestUnitGenericClusterPayloadUnchanged(t *testing.T) {
	t.Parallel()

	plan := testHKSPlan(t, false)
	plan.ConfigHks = NewConfigHksValueNull()
	plan.Config = types.DynamicValue(types.ObjectValueMust(map[string]attr.Type{"cpuArch": types.StringType},
		map[string]attr.Value{"cpuArch": types.StringValue("x86_64")}))
	plan.Server = testServer(t, map[string]attr.Value{
		"lvm_enabled": types.BoolValue(false),
		"ssh_hosts": types.SetValueMust((SshHostsValue{}).Type(context.Background()), []attr.Value{
			NewSshHostsValueMust((SshHostsValue{}).AttributeTypes(context.Background()), map[string]attr.Value{
				"ip": types.StringValue("10.0.0.1"), "name": types.StringValue("host1"),
			}),
		}),
	})

	req := &sdk.AddClusterRequest{Cluster: &sdk.AddClusterRequestCluster{}}
	diags := buildCreateClusterServer(context.Background(), plan, plan, req)
	require.False(t, diags.HasError(), "%v", diags)

	data, err := json.Marshal(req.Cluster.Server)
	require.NoError(t, err)
	// lvmEnabled is sent as the string the API reads ("on"/"off"); a boolean
	// is not read.
	require.JSONEq(t, `{"name":"","plan":{},"config":{"cpuArch":"x86_64"},"lvmEnabled":"off",
	  "sshHosts":[{"ip":"10.0.0.1","name":"host1"}]}`, string(data))
	require.False(t, validateHKSConfig(context.Background(), plan, true).HasError())
}

func TestUnitHKSConfigValidation(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	withServer := func(change func(map[string]attr.Value)) func(*testing.T, *ClusterModel) {
		return func(t *testing.T, m *ClusterModel) {
			object, _ := m.Server.ToObjectValue(ctx)
			values := object.Attributes()
			change(values)
			m.Server = testServer(t, values)
		}
	}

	for _, tc := range []struct {
		name   string
		change func(*testing.T, *ClusterModel)
		auth   bool
		want   string
	}{
		{name: "valid"},
		{
			name: "overlapping roles", want: "Duplicate host address",
			change: func(t *testing.T, m *ClusterModel) {
				m.ConfigHks = hksConfigValue(t, testHKSConfig(t, []string{"2001:db8::1"}, []string{"2001:db8:0:0:0:0:0:1"}, nil))
			},
		},
		{
			name: "missing server", want: "Missing server settings",
			change: func(_ *testing.T, m *ClusterModel) {
				m.Server = NewServerValueNull()
			},
		},
		{
			name: "mixed ssh_hosts", want: "role-specific host lists",
			change: withServer(func(v map[string]attr.Value) {
				v["ssh_hosts"] = types.SetUnknown((SshHostsValue{}).Type(ctx))
			}),
		},
		{
			name: "missing service plan", want: "Missing service plan",
			change: withServer(func(v map[string]attr.Value) { v["service_plan_id"] = types.Int64Null() }),
		},
		{
			name: "missing SSH username", want: "Missing SSH username",
			change: withServer(func(v map[string]attr.Value) { v["ssh_username"] = types.StringNull() }),
		},
		{
			name: "invalid SSH port", want: "Invalid SSH port",
			change: withServer(func(v map[string]attr.Value) { v["ssh_port"] = types.Int64Value(70000) }),
		},
		{
			name: "no SSH authentication", auth: true, want: "Missing SSH authentication",
			change: withServer(func(v map[string]attr.Value) { v["ssh_key_pair_id"] = types.Int64Null() }),
		},
		{
			name: "password instead of key pair", auth: true,
			change: withServer(func(v map[string]attr.Value) {
				v["ssh_key_pair_id"] = types.Int64Null()
				v["ssh_password_wo"] = types.StringValue("secret")
			}),
		},
		{
			// A plan never carries the write-only password; auth is checked on config only.
			name:   "plan without key pair",
			change: withServer(func(v map[string]attr.Value) { v["ssh_key_pair_id"] = types.Int64Null() }),
		},
		{
			name: "unknown config deferred",
			change: func(_ *testing.T, m *ClusterModel) {
				m.ConfigHks = NewConfigHksValueUnknown()
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := testHKSPlan(t, true)
			if tc.change != nil {
				tc.change(t, &m)
			}

			diags := validateHKSConfig(ctx, m, tc.auth)
			if tc.want == "" {
				require.False(t, diags.HasError(), "%v", diags)

				return
			}
			require.True(t, diags.HasError())
			require.Contains(t, diags.Errors()[0].Summary()+" "+diags.Errors()[0].Detail(), tc.want)
		})
	}
}

func TestUnitHKSNetworkAddressValidator(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		value string
		cidr  bool
		valid bool
	}{
		{"10.0.0.1", false, true},
		{"2001:db8::1", false, true},
		{"10.0.0.1,10.0.0.2", false, false},
		{"fe80::1%eth0", false, false},
		{"host.example.com", false, false},
		{"172.20.0.0/16", true, true},
		{"172.20.0.0/33", true, false},
	} {
		resp := &validator.StringResponse{}
		networkAddressValidator{cidr: tc.cidr}.ValidateString(context.Background(), validator.StringRequest{
			ConfigValue: types.StringValue(tc.value),
		}, resp)
		require.Equal(t, !tc.valid, resp.Diagnostics.HasError(), tc.value)
	}
}

func TestUnitHKSWorkerRequestMatchesCLI(t *testing.T) {
	t.Parallel()

	plan := testHKSPlan(t, false)
	plan.CloudId = types.Int64Value(2)
	config, diags := decodeHKSConfig(context.Background(), plan.ConfigHks)
	require.False(t, diags.HasError())

	request := buildHKSWorkerRequest(plan, config, types.StringNull(), 60, "PCAI-worker-2", "192.0.2.250")
	data, err := json.Marshal(request)
	require.NoError(t, err)
	// The shape `morpheus clusters add-worker --curl` sends for a Manual
	// layout, with the cluster's own server options. The key pair goes as
	// sshKeyPair, from which the API derives config.provisionKey itself and
	// which it also uses for the connectivity check; the cloud is left to
	// the API's default, the cluster's own.
	require.JSONEq(t, `{"server": {
	  "config": {"createUser": null},
	  "serverType": {"id": 60},
	  "name": "PCAI-worker-2",
	  "hostname": "PCAI-worker-2",
	  "plan": {"id": 4},
	  "nodeCount": 1,
	  "sshHost": "192.0.2.250",
	  "sshPort": 22,
	  "sshUsername": "ubuntu",
	  "sshKeyPair": {"id": 5},
	  "lvmEnabled": "off",
	  "dataDevice": "/dev/sdb",
	  "softwareRaid": false,
	  "network": {"name": "eth0"},
	  "visibility": "private"
	}}`, string(data))

	object, diags := plan.Server.ToObjectValue(context.Background())
	require.False(t, diags.HasError())
	values := object.Attributes()
	values["ssh_key_pair_id"] = types.Int64Null()
	plan.Server = testServer(t, values)

	request = buildHKSWorkerRequest(plan, config, types.StringValue("secret"), 60, "w", "192.0.2.250")
	data, err = json.Marshal(request)
	require.NoError(t, err)
	require.Contains(t, string(data), `"sshPassword":"secret"`)
	require.NotContains(t, string(data), "sshKeyPair")
}

func TestUnitHKSNextWorkerName(t *testing.T) {
	t.Parallel()

	workers := []hksWorker{
		{Name: new("PCAI-worker-1")},
		{Name: new("PCAI-worker-3")},
		{Name: new("PCAI-master-1")},
		{Name: new("other")},
	}
	require.Equal(t, "PCAI-worker-4", nextWorkerName("PCAI", workers, 0))
	require.Equal(t, "PCAI-worker-5", nextWorkerName("PCAI", workers, 1))
	require.Equal(t, "PCAI-worker-1", nextWorkerName("PCAI", nil, 0))
}

func TestUnitHKSFindWorkerByAddress(t *testing.T) {
	t.Parallel()

	workers := []hksWorker{
		{Id: new(int64(23)), SshHost: new("10.235.48.163")},
		{Id: new(int64(24)), InternalIp: new("2001:db8::1")},
	}

	address, _ := parseHostAddress("10.235.48.163")
	require.Equal(t, int64(23), *findHKSWorker(workers, address).Id)

	address, _ = parseHostAddress("2001:db8:0:0:0:0:0:1")
	require.Equal(t, int64(24), *findHKSWorker(workers, address).Id, "IPv6 spellings must match")

	address, _ = parseHostAddress("10.235.48.164")
	require.Nil(t, findHKSWorker(workers, address))
}

func TestUnitHKSWorkerChangesKeepClusterInPlace(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	modifier := hksConfigRequiresReplace()
	requiresReplace := func(state, plan types.Object) bool {
		resp := &planmodifier.ObjectResponse{PlanValue: plan}
		modifier.PlanModifyObject(ctx, planmodifier.ObjectRequest{
			StateValue: state, PlanValue: plan, ConfigValue: plan,
			State: tfsdk.State{Raw: emptyObjectValue()}, Plan: tfsdk.Plan{Raw: emptyObjectValue()},
		}, resp)

		return resp.RequiresReplace
	}

	base := testHKSConfig(t, []string{"10.0.0.11"}, []string{"10.0.0.21", "10.0.0.22"}, nil)
	require.False(t, requiresReplace(base, testHKSConfig(t, []string{"10.0.0.11"}, []string{"10.0.0.21"}, nil)),
		"removing a worker must not replace the cluster")
	require.False(t, requiresReplace(base, testHKSConfig(t, []string{"10.0.0.11"},
		[]string{"10.0.0.21", "10.0.0.22", "10.0.0.23"}, nil)),
		"adding a worker must not replace the cluster")
	require.True(t, requiresReplace(base, testHKSConfig(t, []string{"10.0.0.19"}, []string{"10.0.0.21", "10.0.0.22"}, nil)),
		"changing a master must replace the cluster")
	require.True(t, requiresReplace(base, testHKSConfig(t, []string{"10.0.0.11"},
		[]string{"10.0.0.21", "10.0.0.22"}, testLoadBalancer())),
		"changing the load balancer must replace the cluster")

	changedCidr, diags := decodeHKSConfig(ctx, hksConfigValue(t, base))
	require.False(t, diags.HasError())
	changedCidr.PodCidr = types.StringValue("10.10.0.0/16")
	changed, diags := types.ObjectValueFrom(ctx, base.AttributeTypes(ctx), changedCidr)
	require.False(t, diags.HasError())
	require.True(t, requiresReplace(base, changed), "changing a CIDR must replace the cluster")
}

func TestUnitHKSReadWorkerHostsKeepsConfiguredSpelling(t *testing.T) {
	t.Parallel()

	client := testClient(t, func(w http.ResponseWriter, req *http.Request) {
		require.Equal(t, "/api/clusters/42/workers", req.URL.Path)
		_, _ = w.Write([]byte(`{"workers":[{"id":1,"sshHost":"2001:db8::1"},{"id":2,"sshHost":"192.0.2.30"}]}`))
	})
	prior := testHosts("2001:db8:0:0:0:0:0:1", "192.0.2.31")

	// By default the configured spelling is kept for a matching worker, a
	// worker removed in Morpheus (192.0.2.31) drops out of worker_hosts, and a
	// worker Terraform never configured (192.0.2.30) stays out of worker_hosts,
	// is listed in worker_hosts_all and is reported.
	managed, all, unmanaged, ok := readHKSWorkerHosts(context.Background(), client, 42, prior, false)
	require.True(t, ok)
	require.True(t, managed.Equal(testHosts("2001:db8:0:0:0:0:0:1")), "%v", managed)
	require.True(t, all.Equal(testHosts("2001:db8:0:0:0:0:0:1", "192.0.2.30")), "%v", all)
	require.Equal(t, []string{"192.0.2.30"}, unmanaged)

	// With remove_unmanaged_nodes the configured set is the whole membership:
	// the unconfigured worker lands in worker_hosts, so the plan shows its removal.
	managed, all, unmanaged, ok = readHKSWorkerHosts(context.Background(), client, 42, prior, true)
	require.True(t, ok)
	require.True(t, managed.Equal(testHosts("2001:db8:0:0:0:0:0:1", "192.0.2.30")), "%v", managed)
	require.True(t, all.Equal(managed))
	require.Empty(t, unmanaged)
}

func TestUnitHKSReadWorkerHostsKeepsPriorOnError(t *testing.T) {
	t.Parallel()

	client := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})

	prior := testHosts("192.0.2.21")
	managed, _, _, ok := readHKSWorkerHosts(context.Background(), client, 42, prior, false)
	require.False(t, ok)
	require.True(t, managed.Equal(prior))
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func testClient(t *testing.T, handler http.HandlerFunc) *sdk.APIClient {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		handler(w, req)
	}))
	t.Cleanup(srv.Close)

	cfg := sdk.NewConfiguration()
	cfg.Servers[0].URL = srv.URL

	return sdk.NewAPIClient(cfg)
}

func hksConfigType() types.ObjectType {
	return types.ObjectType{AttrTypes: ConfigHksValue{}.AttributeTypes(context.Background())}
}

// hksConfigValue converts a config_hks object into the generated value type
// the model holds.
func hksConfigValue(t *testing.T, object types.Object) ConfigHksValue {
	t.Helper()

	value, diags := NewConfigHksValue(object.AttributeTypes(context.Background()), object.Attributes())
	require.False(t, diags.HasError(), "%v", diags)

	return value
}

func hksObject(t *testing.T, typ attr.Type, value any) types.Object {
	t.Helper()

	object, diags := types.ObjectValueFrom(context.Background(), typ.(types.ObjectType).AttrTypes, value)
	require.False(t, diags.HasError(), "%v", diags)

	return object
}

func testHosts(hosts ...string) types.Set {
	values := make([]attr.Value, len(hosts))
	for i, host := range hosts {
		values[i] = types.StringValue(host)
	}

	return types.SetValueMust(types.StringType, values)
}

// testServer builds a server block, leaving every attribute not given null.
func testServer(t *testing.T, values map[string]attr.Value) ServerValue {
	t.Helper()

	ctx := context.Background()
	for name, typ := range (ServerValue{}).AttributeTypes(ctx) {
		if _, present := values[name]; present {
			continue
		}

		value, err := typ.ValueFromTerraform(ctx, tftypes.NewValue(typ.TerraformType(ctx), nil))
		require.NoError(t, err)
		values[name] = value
	}

	server, diags := NewServerValue((ServerValue{}).AttributeTypes(ctx), values)
	require.False(t, diags.HasError(), "%v", diags)

	return server
}

func testHKSConfig(t *testing.T, masters, workers []string, lb *HKSLoadBalancerModel) types.Object {
	t.Helper()

	attrs := hksConfigType().AttrTypes
	lbValue := types.ObjectNull(attrs["load_balancer"].(types.ObjectType).AttrTypes)
	if lb != nil {
		lbValue = hksObject(t, attrs["load_balancer"], lb)
	}

	return hksObject(t, hksConfigType(), HKSConfigModel{
		PodCidr:              types.StringValue("172.20.0.0/16"),
		ServiceCidr:          types.StringValue("172.30.0.0/16"),
		ClusterRepoAccountId: types.Int64Value(8),
		ImageServerEnabled:   types.BoolValue(true),
		CreateUser:           types.BoolNull(),
		LoadBalancer:         lbValue,
		Manual: hksObject(t, attrs["manual"], HKSManualModel{
			MasterHosts:    testHosts(masters...),
			WorkerHosts:    testHosts(workers...),
			WorkerHostsAll: types.SetNull(types.StringType),
		}),
	})
}

func testLoadBalancer() *HKSLoadBalancerModel {
	return &HKSLoadBalancerModel{
		TypeId:         types.StringValue("-4"),
		LoadBalancerId: types.Int64Null(),
		VipAddress:     types.StringNull(),
		VipPoolId:      types.Int64Value(7),
	}
}

// testHKSPlan is a Hybrid (or, with ha, Hybrid HA) cluster plan.
func testHKSPlan(t *testing.T, ha bool) ClusterModel {
	t.Helper()

	masters := []string{"10.0.0.11"}
	var lb *HKSLoadBalancerModel
	if ha {
		masters = append(masters, "10.0.0.12", "10.0.0.13")
		lb = testLoadBalancer()
	}

	return ClusterModel{
		Name:      types.StringValue("test-hks"),
		LayoutId:  types.Int64Value(146),
		Config:    types.DynamicNull(),
		ConfigHks: hksConfigValue(t, testHKSConfig(t, masters, []string{"10.0.0.21"}, lb)),
		Server: testServer(t, map[string]attr.Value{
			"service_plan_id": types.Int64Value(4),
			"ssh_username":    types.StringValue("ubuntu"),
			"ssh_key_pair_id": types.Int64Value(5),
			"visibility":      types.StringValue("private"),
		}),
	}
}

// buildTestHKSRequest builds the create request the way Create does, minus
// the API calls that validate the layout and service plan.
func buildTestHKSRequest(t *testing.T, plan ClusterModel, layout hksLayout) *sdk.AddClusterRequest {
	t.Helper()

	ctx := context.Background()
	req := &sdk.AddClusterRequest{Cluster: &sdk.AddClusterRequestCluster{}}
	diags := buildCreateClusterServer(ctx, plan, plan, req)
	require.False(t, diags.HasError(), "%v", diags)

	config, diags := decodeHKSConfig(ctx, plan.ConfigHks)
	require.False(t, diags.HasError(), "%v", diags)

	diags = addHKSToCreateRequest(ctx, plan, config, layout, req.Cluster)
	require.False(t, diags.HasError(), "%v", diags)
	require.Equal(t, clusterTypeCodeKubernetes, *req.Cluster.Type.String)

	return req
}

func emptyObjectValue() tftypes.Value {
	return tftypes.NewValue(tftypes.Object{AttributeTypes: map[string]tftypes.Type{}}, map[string]tftypes.Value{})
}

// A worker's serverOs is the OS type object, whose owner is either an object
// or the string "System", and whose vendor, category and osVersion can be
// null; the generated model must decode every form the API renders.
func TestUnitHKSWorkerServerOsDecodes(t *testing.T) {
	t.Parallel()

	for name, owner := range map[string]string{
		"built-in": `"System"`,
		"tenant":   `{"id":1,"name":"Tenant"}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var worker sdk.ListClusterWorkers200ResponseAllOfWorkersInner
			require.NoError(t, json.Unmarshal([]byte(`{"id":7,"name":"w1","status":"provisioned","serverOs":{
			  "id":3,"code":"ubuntu.24.04.64","name":"Ubuntu 24.04","vendor":null,"category":null,
			  "osVersion":null,"osFamily":"ubuntu","platform":"linux","bitCount":64,"owner":`+owner+`}}`), &worker))
			require.NotNil(t, worker.ServerOs)
			require.Equal(t, "ubuntu.24.04.64", *worker.ServerOs.Code)
			require.Nil(t, worker.ServerOs.Vendor.Get())
			require.Nil(t, worker.ServerOs.OsVersion.Get())
			require.NotNil(t, worker.ServerOs.Owner)
			if name == "built-in" {
				require.NotNil(t, worker.ServerOs.Owner.String)
				require.Equal(t, "System", *worker.ServerOs.Owner.String)
			} else {
				require.NotNil(t, worker.ServerOs.Owner.ListClusterWorkers200ResponseAllOfWorkersInnerServerOsOwnerOneOf)
				require.Equal(t, int64(1), *worker.ServerOs.Owner.ListClusterWorkers200ResponseAllOfWorkersInnerServerOsOwnerOneOf.Id)
			}
		})
	}
}
