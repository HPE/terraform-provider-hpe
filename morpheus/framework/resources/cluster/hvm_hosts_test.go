// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster_test

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/cluster"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
	"github.com/HPE/terraform-provider-hpe/provider/adapter"
)

const hvmResourceName = "hpe_morpheus_cluster.hvm"

func TestUnitTerraformHVMImportThenScale(t *testing.T) {
	requireTerraform(t)
	cluster.SetHVMHostTimingForTest(t, 50*time.Millisecond)
	appliance := newFakeAppliance(t, hksSingle)
	appliance.hvm = true
	appliance.createCluster(map[string]any{
		"layout": map[string]any{"id": 100},
		"server": map[string]any{
			"plan": map[string]any{"id": 1}, "sshUsername": "ubuntu", "sshKeyPair": map[string]any{"id": 1},
			"lvmEnabled": "off",
			"sshHosts":   []any{map[string]any{"name": "host1", "ip": "192.0.2.11"}, map[string]any{"name": "host2", "ip": "192.0.2.12"}},
			"config": map[string]any{
				"cpuArch": "x86_64", "cpuModel": "host-model", "powerPolicy": "balanced",
				"dynamicPlacementMode": "off", "virtSwitchName": "vswitch0", "dns1": "192.0.2.53",
			},
		},
	})
	appliance.cluster["name"] = "hvm"
	url := appliance.start()
	base := hvmConfig(url, hvmHosts(1, 2), "")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{Config: base, ResourceName: hvmResourceName, ImportStateId: "42", ImportState: true, ImportStatePersist: true},
			{Config: base, PlanOnly: true, ExpectNonEmptyPlan: false},
			{Config: hvmConfig(url, hvmHosts(1, 2, 3), ""), ConfigPlanChecks: expectHVMInPlace()},
			{Config: base, ConfigPlanChecks: expectHVMInPlace()},
		},
	})
}

// Import records every host of the cluster in ssh_hosts: adoption takes over
// the whole membership. A configuration that then lists fewer hosts is an
// ordinary removal — the first plan after import shows it as an in-place
// update and the apply removes the host — and the guest check still applies:
// with a virtual machine on the unlisted host, the removal is refused and the
// host stays. Hosts are "unmanaged" only when they join after adoption.
func TestUnitTerraformHVMImportUnderShorterConfiguration(t *testing.T) {
	requireTerraform(t)
	cluster.SetHVMHostTimingForTest(t, 50*time.Millisecond)
	appliance := newFakeAppliance(t, hksSingle)
	appliance.hvm = true
	appliance.createCluster(map[string]any{
		"layout": map[string]any{"id": 100},
		"server": map[string]any{
			"plan": map[string]any{"id": 1}, "sshUsername": "ubuntu", "sshKeyPair": map[string]any{"id": 1},
			"lvmEnabled": "off",
			"sshHosts": []any{
				map[string]any{"name": "host1", "ip": "192.0.2.11"},
				map[string]any{"name": "host2", "ip": "192.0.2.12"},
				map[string]any{"name": "host3", "ip": "192.0.2.13"},
			},
			"config": map[string]any{
				"cpuArch": "x86_64", "cpuModel": "host-model", "powerPolicy": "balanced",
				"dynamicPlacementMode": "off", "virtSwitchName": "vswitch0", "dns1": "192.0.2.53",
			},
		},
	})
	appliance.cluster["name"] = "hvm"
	appliance.vmsOnHost = map[string][]string{"192.0.2.13": {"web-1"}}
	url := appliance.start()
	shorter := hvmConfig(url, hvmHosts(1, 2), "")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: shorter, ResourceName: hvmResourceName, ImportStateId: "42", ImportState: true, ImportStatePersist: true,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					// All three hosts are recorded as managed on import.
					if got := states[0].Attributes["server.ssh_hosts.#"]; got != "3" {
						return fmt.Errorf("imported ssh_hosts.# = %s, want 3", got)
					}

					return nil
				},
			},
			{
				// The shorter configuration plans the removal of the unlisted host, in
				// place, which the guest check refuses while a virtual machine runs there.
				Config:           shorter,
				ConfigPlanChecks: expectHVMInPlace(),
				ExpectError:      regexp.MustCompile(`(?s)Host still runs virtual machines.*192\.0\.2\.13`),
			},
			{
				// Once the host is empty, the apply removes it: the configured set is the membership.
				PreConfig:        func() { appliance.vmsOnHost = nil },
				Config:           shorter,
				ConfigPlanChecks: expectHVMInPlace(),
				Check: resource.ComposeTestCheckFunc(
					appliance.expectWorkers("192.0.2.11,192.0.2.12"),
					resource.TestCheckResourceAttr(hvmResourceName, "server.ssh_hosts.#", "2"),
					resource.TestCheckResourceAttr(hvmResourceName, "remove_unmanaged_nodes", "false"),
				),
			},
		},
	})
}

// hvmConfig renders an HVM 2.0 cluster on existing machines. hosts is HCL
// list body for server.ssh_hosts; extra is appended at the top level.
func hvmConfig(url, hosts, extra string) string {
	return fmt.Sprintf(`
provider "hpe" {
  morpheus {
    url          = %q
    access_token = "test-token"
  }
}

resource "hpe_morpheus_cluster" "hvm" {
  name      = "hvm"
  cloud_id  = 1
  group_id  = 1
  layout_id = 100%s
  config_hvm = {
    cpu_arch          = "x86_64"
    cpu_model         = "host-model"
    power_policy      = "balanced"
    dynamic_placement = false
    virt_switch_name  = "vswitch0"
    dns1              = "192.0.2.53"
  }
  server = {
    service_plan_id = 1
    ssh_hosts       = [%s]
    ssh_username    = "ubuntu"
    ssh_key_pair_id = 1
    lvm_enabled     = false
  }
}
`, url, extra, hosts)
}

// hvmHosts renders ssh_hosts entries: host<n> at 192.0.2.1<n>.
func hvmHosts(indexes ...int) string {
	entries := make([]string, 0, len(indexes))
	for _, i := range indexes {
		entries = append(entries, fmt.Sprintf(`{ name = "host%d", ip = "192.0.2.1%d" }`, i, i))
	}

	return strings.Join(entries, ", ")
}

// Hosts are added, renamed and removed in place; a host removed outside
// Terraform is re-added; the add request derives everything but the address
// and name from the cluster.
func TestUnitTerraformHVMHostChanges(t *testing.T) {
	requireTerraform(t)
	cluster.SetHVMHostTimingForTest(t, 50*time.Millisecond)

	appliance := newFakeAppliance(t, hksSingle)
	appliance.hvm = true
	url := appliance.start()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: hvmConfig(url, hvmHosts(1, 2), ""),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(hvmResourceName, "cluster_type_code", "mvm-cluster"),
					resource.TestCheckResourceAttr(hvmResourceName, "server.ssh_hosts.#", "2"),
					resource.TestCheckResourceAttr(hvmResourceName, "server.ssh_hosts_all.#", "2"),
					appliance.expectWorkers("192.0.2.11,192.0.2.12"),
				),
			},
			{
				// Add a host: the cluster's SSH settings, plan, layout host type and
				// HVM configuration go with it; the plan shows it joining ssh_hosts_all.
				Config:           hvmConfig(url, hvmHosts(1, 2, 3), ""),
				ConfigPlanChecks: expectHVMInPlaceWithHosts("192.0.2.11=host1", "192.0.2.12=host2", "192.0.2.13=host3"),
				Check: resource.ComposeTestCheckFunc(
					appliance.expectWorkers("192.0.2.11,192.0.2.12,192.0.2.13"),
					resource.TestCheckResourceAttr(hvmResourceName, "server.ssh_hosts_all.#", "3"),
					func(*terraform.State) error {
						added := appliance.added[len(appliance.added)-1]
						serverType, _ := added["serverType"].(map[string]any)
						keyPair, _ := added["sshKeyPair"].(map[string]any)
						plan, _ := added["plan"].(map[string]any)
						config, _ := added["config"].(map[string]any)

						switch {
						case added["sshHost"] != "192.0.2.13" || added["name"] != "host3":
							return fmt.Errorf("host = %v %v", added["sshHost"], added["name"])
						case fmt.Sprint(serverType["id"]) != "18":
							return fmt.Errorf("serverType = %v, want the layout's hypervisor type 18", serverType)
						case fmt.Sprint(plan["id"]) != "1" || fmt.Sprint(keyPair["id"]) != "1" || added["sshUsername"] != "ubuntu":
							return fmt.Errorf("plan/ssh settings do not match the cluster: %v", added)
						case config["cpuArch"] != "x86_64" || config["virtSwitchName"] != "vswitch0" ||
							config["dynamicPlacementMode"] != "off" || config["dns1"] != "192.0.2.53":
							return fmt.Errorf("HVM config does not match the cluster's config_hvm: %v", config)
						case added["lvmEnabled"] != "off":
							return fmt.Errorf("lvmEnabled = %v, want off", added["lvmEnabled"])
						}

						return nil
					},
				),
			},
			{
				// Rename a host in place.
				Config:           strings.Replace(hvmConfig(url, hvmHosts(1, 2, 3), ""), `name = "host2"`, `name = "second"`, 1),
				ConfigPlanChecks: expectHVMInPlaceWithHosts("192.0.2.11=host1", "192.0.2.12=second", "192.0.2.13=host3"),
				Check: func(*terraform.State) error {
					for _, w := range appliance.workers {
						if w["sshHost"] == "192.0.2.12" && w["name"] != "second" {
							return fmt.Errorf("host 192.0.2.12 named %v, want second", w["name"])
						}
					}

					return nil
				},
			},
			{
				// Remove a host: exactly that one goes, as a server, and the plan
				// says so, in ssh_hosts_all too.
				Config:           hvmConfig(url, hvmHosts(1, 3), ""),
				ConfigPlanChecks: expectHVMInPlaceWithHosts("192.0.2.11=host1", "192.0.2.13=host3"),
				Check: resource.ComposeTestCheckFunc(
					appliance.expectWorkers("192.0.2.11,192.0.2.13"),
					func(*terraform.State) error {
						if fmt.Sprint(appliance.removed) != "[192.0.2.12]" {
							return fmt.Errorf("removed = %v, want [192.0.2.12]", appliance.removed)
						}

						return nil
					},
				),
			},
			{
				// A host removed outside Terraform shows as drift and is re-added.
				PreConfig:        func() { appliance.dropWorker("192.0.2.13") },
				Config:           hvmConfig(url, hvmHosts(1, 3), ""),
				ConfigPlanChecks: expectHVMInPlace(),
				Check:            appliance.expectWorkers("192.0.2.11,192.0.2.13"),
			},
			{
				// Any other server change still replaces the cluster, and the
				// replacement's computed values are not taken from the prior
				// state: Terraform plans the replacement with no prior state.
				Config: strings.Replace(hvmConfig(url, hvmHosts(1, 3), ""), `ssh_username    = "ubuntu"`, `ssh_username    = "root"`, 1),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(hvmResourceName, plancheck.ResourceActionDestroyBeforeCreate),
						plancheck.ExpectUnknownValue(hvmResourceName, tfjsonpath.New("cpu_placement_mode")),
						plancheck.ExpectUnknownValue(hvmResourceName, tfjsonpath.New("server").AtMapKey("ssh_hosts_all")),
					},
				},
			},
		},
	})
}

// The plan promises ssh_hosts_all (see hvmHostsAllPlan). A host that joins
// the cluster outside Terraform between the plan and the apply's read-back
// is recorded as drift on the next refresh, not as an inconsistent apply.
func TestUnitTerraformHVMHostJoinsDuringApply(t *testing.T) {
	requireTerraform(t)
	cluster.SetHVMHostTimingForTest(t, 50*time.Millisecond)

	appliance := newFakeAppliance(t, hksSingle)
	appliance.hvm = true
	url := appliance.start()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: hvmConfig(url, hvmHosts(1, 2), ""),
				Check:  appliance.expectWorkers("192.0.2.11,192.0.2.12"),
			},
			{
				PreConfig:        func() { appliance.joinDuringApply = "192.0.2.19" },
				Config:           hvmConfig(url, hvmHosts(1, 2, 3), ""),
				ConfigPlanChecks: expectHVMInPlaceWithHosts("192.0.2.11=host1", "192.0.2.12=host2", "192.0.2.13=host3"),
				Check: resource.ComposeTestCheckFunc(
					appliance.expectWorkers("192.0.2.11,192.0.2.12,192.0.2.13,192.0.2.19"),
					resource.TestCheckResourceAttr(hvmResourceName, "server.ssh_hosts_all.#", "3"),
				),
			},
			{
				Config: hvmConfig(url, hvmHosts(1, 2, 3), ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.TestCheckResourceAttr(hvmResourceName, "server.ssh_hosts_all.#", "4"),
			},
		},
	})
}

// A host that still runs virtual machines is not removed.
func TestUnitTerraformHVMHostWithVMsIsKept(t *testing.T) {
	requireTerraform(t)
	cluster.SetHVMHostTimingForTest(t, 50*time.Millisecond)

	appliance := newFakeAppliance(t, hksSingle)
	appliance.hvm = true
	appliance.vmsOnHost = map[string][]string{"192.0.2.12": {"web-1", "db-1"}}
	url := appliance.start()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{Config: hvmConfig(url, hvmHosts(1, 2), "")},
			{
				Config:      hvmConfig(url, hvmHosts(1), ""),
				ExpectError: regexp.MustCompile(`runs\s+2\s+virtual\s+machine`),
			},
			{
				// With the machines gone, the removal goes through.
				PreConfig:        func() { appliance.vmsOnHost = nil },
				Config:           hvmConfig(url, hvmHosts(1), ""),
				ConfigPlanChecks: expectHVMInPlace(),
				Check:            appliance.expectWorkers("192.0.2.11"),
			},
		},
	})
}

// A delete-approval policy makes Morpheus accept a host removal and hold it:
// the apply reports that at once rather than waiting for a record that will
// not disappear, and the host stays managed.
func TestUnitTerraformHVMRemovalAwaitsApproval(t *testing.T) {
	requireTerraform(t)
	cluster.SetHVMHostTimingForTest(t, 50*time.Millisecond)
	appliance := newFakeAppliance(t, hksSingle)
	appliance.hvm = true
	appliance.deleteAwaitsApproval = true
	url := appliance.start()

	started := time.Now()
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{Config: hvmConfig(url, hvmHosts(1, 2), "")},
			{
				Config:      hvmConfig(url, hvmHosts(1), ""),
				ExpectError: regexp.MustCompile(`(?s)removal awaits approval.*Approve it there`),
			},
		},
	})
	if time.Since(started) > 20*time.Second {
		t.Fatalf("the apply took %s: a held removal must be reported at once", time.Since(started))
	}
	appliance.mu.Lock()
	defer appliance.mu.Unlock()
	// The test case's final destroy removes the cluster itself; the host
	// removal path must have removed nothing.
	if appliance.deleteCalls != 1 || len(appliance.removed) != 0 {
		t.Fatalf("host delete calls = %d, removed = %v; want one accepted-and-held removal and no host removed",
			appliance.deleteCalls, appliance.removed)
	}
}

// Morpheus runs a host's post-provision steps after it reports provisioned,
// on every cluster. The add waits for them: it ends when they complete, at
// once with the history entry when they fail (here on a cluster without
// SDN, where nothing else would notice), and with its own message when they
// do not finish in time.
func TestUnitTerraformHVMPostProvision(t *testing.T) {
	requireTerraform(t)

	t.Run("waited for", func(t *testing.T) {
		cluster.SetHVMHostTimingForTest(t, 50*time.Millisecond)
		appliance := newFakeAppliance(t, hksSingle)
		appliance.hvm = true
		appliance.postProvisionPolls = 3
		url := appliance.start()

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
			Steps: []resource.TestStep{
				{Config: hvmConfig(url, hvmHosts(1, 2), "")},
				{
					Config:           hvmConfig(url, hvmHosts(1, 2, 3), ""),
					ConfigPlanChecks: expectHVMInPlace(),
					Check: resource.ComposeTestCheckFunc(
						appliance.expectWorkers("192.0.2.11,192.0.2.12,192.0.2.13"),
						func(*terraform.State) error {
							appliance.mu.Lock()
							defer appliance.mu.Unlock()
							if appliance.historyReads <= appliance.postProvisionPolls {
								return fmt.Errorf("the add returned after %d history reads; it must wait for the post-provision steps",
									appliance.historyReads)
							}

							return nil
						},
					),
				},
			},
		})
	})

	t.Run("failed, without SDN", func(t *testing.T) {
		cluster.SetHVMHostTimingForTest(t, 50*time.Millisecond)
		appliance := newFakeAppliance(t, hksSingle)
		appliance.hvm = true
		appliance.postProvisionFailHost = "192.0.2.13"
		url := appliance.start()

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
			Steps: []resource.TestStep{
				{Config: hvmConfig(url, hvmHosts(1, 2), "")},
				{
					Config:      hvmConfig(url, hvmHosts(1, 2, 3), ""),
					ExpectError: regexp.MustCompile(`(?s)post-provision steps failed.*history entry 60\d`),
				},
			},
		})
	})

	t.Run("not finished in time", func(t *testing.T) {
		cluster.SetHVMHostTimingForTest(t, 50*time.Millisecond)
		cluster.SetHVMPostProvisionTimingForTest(t, 1*time.Second, 1*time.Second)
		appliance := newFakeAppliance(t, hksSingle)
		appliance.hvm = true
		appliance.postProvisionPolls = 1000
		url := appliance.start()

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
			Steps: []resource.TestStep{
				{Config: hvmConfig(url, hvmHosts(1, 2), "")},
				{
					Config:      hvmConfig(url, hvmHosts(1, 2, 3), ""),
					ExpectError: regexp.MustCompile(`(?s)post-provision steps for the host\s+had not\s+finished within`),
				},
			},
		})
	})
}

// A host whose add fails in Morpheus's post-provision steps keeps the status
// provisioned, so on an SDN-enabled cluster the add fails fast on the
// recorded history entry instead of waiting for an onboarding that never
// starts; the failed host carries no SDN state and can be taken out again.
func TestUnitTerraformHVMSDNPostProvisionFailure(t *testing.T) {
	requireTerraform(t)
	cluster.SetHVMHostTimingForTest(t, 50*time.Millisecond)
	cluster.SetHVMSDNTimingForTest(t, 30*time.Second, 100*time.Millisecond)

	appliance := newFakeAppliance(t, hksSingle)
	appliance.hvm, appliance.sdn = true, true
	appliance.postProvisionFailHost = "192.0.2.13"
	url := appliance.start()

	started := time.Now()
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{Config: hvmConfig(url, hvmHosts(1, 2), "")},
			{
				Config:      hvmConfig(url, hvmHosts(1, 2, 3), ""),
				ExpectError: regexp.MustCompile(`(?s)post-provision steps failed.*history entry 60\d`),
			},
			{
				// Terraform never recorded the failed host, so it is an unmanaged
				// one. remove_unmanaged_nodes takes effect on the refresh after it
				// is recorded: this apply records the setting ...
				PreConfig:          func() { appliance.postProvisionFailHost = "" },
				Config:             hvmConfig(url, hvmHosts(1, 2), "\n  remove_unmanaged_nodes = true"),
				ConfigPlanChecks:   expectHVMInPlace(),
				ExpectNonEmptyPlan: true,
				Check:              appliance.expectWorkers("192.0.2.11,192.0.2.12,192.0.2.13"),
			},
			{
				// ... and the next one removes the failed host, which the SDN
				// check allows: nothing is in flight for it.
				Config:           hvmConfig(url, hvmHosts(1, 2), "\n  remove_unmanaged_nodes = true"),
				ConfigPlanChecks: expectHVMInPlace(),
				Check:            appliance.expectWorkers("192.0.2.11,192.0.2.12"),
			},
		},
	})
	if time.Since(started) > 20*time.Second {
		t.Fatalf("the add took %s: it must fail on the history entry, not on the SDN timeout", time.Since(started))
	}
}

// With evacuate_hosts_on_removal, a host that still runs virtual machines is
// put into maintenance mode, which migrates them, and removed once empty; a
// refusal by Morpheus (a pinned guest) and a migration that never finishes
// both leave the host in place.
func TestUnitTerraformHVMEvacuateOnRemoval(t *testing.T) {
	requireTerraform(t)
	evacuate := "\n  evacuate_hosts_on_removal = true"

	t.Run("migrated", func(t *testing.T) {
		cluster.SetHVMHostTimingForTest(t, 50*time.Millisecond)
		appliance := newFakeAppliance(t, hksSingle)
		appliance.hvm = true
		appliance.vmsOnHost = map[string][]string{"192.0.2.12": {"web-1", "db-1"}}
		appliance.maintenancePolls = 3
		url := appliance.start()

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
			Steps: []resource.TestStep{
				{Config: hvmConfig(url, hvmHosts(1, 2), evacuate)},
				{
					Config:           hvmConfig(url, hvmHosts(1), evacuate),
					ConfigPlanChecks: expectHVMInPlace(),
					Check: resource.ComposeTestCheckFunc(
						appliance.expectWorkers("192.0.2.11"),
						func(*terraform.State) error {
							appliance.mu.Lock()
							defer appliance.mu.Unlock()
							switch {
							case appliance.maintenanceCalls != 1:
								return fmt.Errorf("maintenance mode entered %d times, want once", appliance.maintenanceCalls)
							case appliance.maintenanceReads["192.0.2.12"] <= appliance.maintenancePolls+1:
								return fmt.Errorf("the host was removed after %d reads of its guests; the removal must wait until it is "+
									"empty and recorded in maintenance", appliance.maintenanceReads["192.0.2.12"])
							case fmt.Sprint(appliance.removed) != "[192.0.2.12]":
								return fmt.Errorf("removed = %v, want [192.0.2.12]", appliance.removed)
							}

							return nil
						},
					),
				},
			},
		})
	})

	t.Run("refused by Morpheus", func(t *testing.T) {
		cluster.SetHVMHostTimingForTest(t, 50*time.Millisecond)
		appliance := newFakeAppliance(t, hksSingle)
		appliance.hvm = true
		appliance.vmsOnHost = map[string][]string{"192.0.2.12": {"web-1"}}
		appliance.maintenanceRefusal = "Server web-1 is pinned and will not allow maintenance"
		url := appliance.start()

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
			Steps: []resource.TestStep{
				{Config: hvmConfig(url, hvmHosts(1, 2), evacuate)},
				{
					Config:      hvmConfig(url, hvmHosts(1), evacuate),
					ExpectError: regexp.MustCompile(`(?s)Host could not be evacuated.*pinned`),
				},
			},
		})
		if len(appliance.removed) != 0 {
			t.Fatalf("a host whose evacuation was refused was removed: %v", appliance.removed)
		}
	})

	t.Run("Morpheus gives up", func(t *testing.T) {
		// Morpheus accepted the request, then ended maintenance mode without
		// moving the guest: reported at once, with Morpheus's message, and the
		// host is neither removed nor claimed to be in maintenance mode.
		cluster.SetHVMHostTimingForTest(t, 50*time.Millisecond)
		cluster.SetHVMEvacuateTimingForTest(t, 30*time.Second)
		appliance := newFakeAppliance(t, hksSingle)
		appliance.hvm = true
		appliance.vmsOnHost = map[string][]string{"192.0.2.12": {"web-1"}}
		appliance.maintenancePolls = 2
		appliance.maintenanceGivesUp = "Not enough capacity available to perform maintenance mode"
		url := appliance.start()

		started := time.Now()
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
			Steps: []resource.TestStep{
				{Config: hvmConfig(url, hvmHosts(1, 2), evacuate)},
				{
					Config: hvmConfig(url, hvmHosts(1), evacuate),
					ExpectError: regexp.MustCompile(`(?s)Host could not be evacuated.*could not put the host into maintenance\s+mode.*` +
						`Not enough capacity.*web-1`),
				},
			},
		})
		if time.Since(started) > 20*time.Second {
			t.Fatalf("the apply took %s: Morpheus giving up must be reported at once, not at the timeout", time.Since(started))
		}
		appliance.mu.Lock()
		defer appliance.mu.Unlock()
		if len(appliance.removed) != 0 {
			t.Fatalf("a host Morpheus could not empty was removed: %v", appliance.removed)
		}
	})

	t.Run("migration never finishes", func(t *testing.T) {
		cluster.SetHVMHostTimingForTest(t, 50*time.Millisecond)
		cluster.SetHVMEvacuateTimingForTest(t, 2*time.Second)
		appliance := newFakeAppliance(t, hksSingle)
		appliance.hvm = true
		appliance.vmsOnHost = map[string][]string{"192.0.2.12": {"web-1"}}
		appliance.maintenanceStalls = true
		url := appliance.start()

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
			Steps: []resource.TestStep{
				{Config: hvmConfig(url, hvmHosts(1, 2), evacuate)},
				{
					Config: hvmConfig(url, hvmHosts(1), evacuate),
					ExpectError: regexp.MustCompile(`(?s)Host could not be evacuated.*did not migrate every virtual\s+machine.*` +
						`status\s+maintenancing`),
				},
			},
		})
		appliance.mu.Lock()
		defer appliance.mu.Unlock()
		if len(appliance.removed) != 0 {
			t.Fatalf("a host that never emptied was removed: %v", appliance.removed)
		}
		for _, worker := range appliance.workers {
			if worker["sshHost"] == "192.0.2.12" && worker["status"] != "maintenancing" {
				t.Fatalf("the host's maintenance job must be left to Morpheus, not interfered with; status = %v", worker["status"])
			}
		}
	})

	t.Run("never started", func(t *testing.T) {
		// Queued and never picked up: reported as such, with the host's state.
		cluster.SetHVMHostTimingForTest(t, 50*time.Millisecond)
		cluster.SetHVMEvacuateTimingForTest(t, 2*time.Second)
		appliance := newFakeAppliance(t, hksSingle)
		appliance.hvm = true
		appliance.vmsOnHost = map[string][]string{"192.0.2.12": {"web-1"}}
		appliance.maintenanceNeverStarts = true
		url := appliance.start()

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
			Steps: []resource.TestStep{
				{Config: hvmConfig(url, hvmHosts(1, 2), evacuate)},
				{
					Config:      hvmConfig(url, hvmHosts(1), evacuate),
					ExpectError: regexp.MustCompile(`(?s)Host could not be evacuated.*had not started the host's maintenance\s+mode`),
				},
			},
		})
		if len(appliance.removed) != 0 {
			t.Fatalf("a host that never emptied was removed: %v", appliance.removed)
		}
	})

	t.Run("job already running", func(t *testing.T) {
		// A previous request's job is still running when the apply starts:
		// no second request is queued; the apply waits for the job.
		cluster.SetHVMHostTimingForTest(t, 50*time.Millisecond)
		appliance := newFakeAppliance(t, hksSingle)
		appliance.hvm = true
		appliance.vmsOnHost = map[string][]string{"192.0.2.12": {"web-1"}}
		appliance.maintenancePolls = 2
		url := appliance.start()

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
			Steps: []resource.TestStep{
				{Config: hvmConfig(url, hvmHosts(1, 2), evacuate)},
				{
					PreConfig: func() { appliance.startMaintenanceJob("192.0.2.12") },
					Config:    hvmConfig(url, hvmHosts(1), evacuate),
					Check: resource.ComposeTestCheckFunc(
						appliance.expectWorkers("192.0.2.11"),
						func(*terraform.State) error {
							appliance.mu.Lock()
							defer appliance.mu.Unlock()
							if appliance.maintenanceCalls != 0 {
								return fmt.Errorf("maintenance mode requested %d times while a job was running; want none", appliance.maintenanceCalls)
							}

							return nil
						},
					),
				},
			},
		})
	})
}

// A host added outside Terraform is left alone by default and reported;
// with remove_unmanaged_nodes it is removed, after a plan that shows it, and
// an apply that would both add and remove hosts is refused.
func TestUnitTerraformHVMUnmanagedHosts(t *testing.T) {
	requireTerraform(t)
	cluster.SetHVMHostTimingForTest(t, 50*time.Millisecond)

	appliance := newFakeAppliance(t, hksSingle)
	appliance.hvm = true
	url := appliance.start()

	base := hvmConfig(url, hvmHosts(1, 2), "")
	authoritative := hvmConfig(url, hvmHosts(1, 2), "\n  remove_unmanaged_nodes = true")
	grown := hvmConfig(url, hvmHosts(1, 2, 3), "\n  remove_unmanaged_nodes = true")

	noRemovals := func(*terraform.State) error {
		if len(appliance.removed) != 0 {
			return fmt.Errorf("removed = %v, want nothing removed", appliance.removed)
		}

		return nil
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{Config: base},
			{
				// By default the host is not in ssh_hosts, is in ssh_hosts_all, and
				// nothing is planned or removed.
				PreConfig: func() { appliance.addUnmanagedWorker("192.0.2.30") },
				Config:    base,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(hvmResourceName, "server.ssh_hosts.#", "2"),
					resource.TestCheckResourceAttr(hvmResourceName, "server.ssh_hosts_all.#", "3"),
					resource.TestCheckTypeSetElemNestedAttrs(hvmResourceName, "server.ssh_hosts_all.*",
						map[string]string{"ip": "192.0.2.30"}),
					noRemovals,
				),
			},
			{
				// Turning remove_unmanaged_nodes on removes nothing by itself: the
				// read after the apply records the host in ssh_hosts, so the plan
				// that follows shows its removal before it happens.
				Config:             authoritative,
				ConfigPlanChecks:   expectHVMInPlace(),
				ExpectNonEmptyPlan: true,
				Check:              noRemovals,
			},
			{
				// That apply removes it.
				Config:           authoritative,
				ConfigPlanChecks: expectHVMInPlace(),
				Check: resource.ComposeTestCheckFunc(
					appliance.expectWorkers("192.0.2.11,192.0.2.12"),
					func(*terraform.State) error {
						if fmt.Sprint(appliance.removed) != "[192.0.2.30]" {
							return fmt.Errorf("removed = %v, want [192.0.2.30]", appliance.removed)
						}

						return nil
					},
				),
			},
			{
				// With the set authoritative, a host to add alongside a host to
				// remove is refused.
				PreConfig:   func() { appliance.addUnmanagedWorker("192.0.2.31") },
				Config:      grown,
				ExpectError: regexp.MustCompile(`Hosts to add and to remove in one apply`),
			},
		},
	})
}

// Invalid host sets fail at plan time.
func TestUnitTerraformHVMHostValidation(t *testing.T) {
	requireTerraform(t)

	for _, tc := range []struct {
		name  string
		hosts string
		want  string
	}{
		{
			name:  "duplicate address",
			hosts: `{ name = "a", ip = "192.0.2.11" }, { name = "b", ip = "192.0.2.11" }`,
			want:  "Duplicate host address",
		},
		{name: "not an address", hosts: `{ name = "a", ip = "host-a" }`, want: "Invalid network address"},
		{name: "no hosts", hosts: ``, want: "No hosts"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			appliance := newFakeAppliance(t, hksSingle)
			appliance.hvm = true
			appliance.readOnly = true
			url := appliance.start()

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
				Steps: []resource.TestStep{{
					Config:      hvmConfig(url, tc.hosts, ""),
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})
		})
	}
}

func expectHVMInPlace() resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(hvmResourceName, plancheck.ResourceActionUpdate)},
	}
}

// expectHVMInPlaceWithHosts is expectHVMInPlace with the plan's ssh_hosts_all
// known and equal to the given "ip=name" entries, and the read-only
// cpu_placement_mode left as recorded rather than "known after apply".
func expectHVMInPlaceWithHosts(hosts ...string) resource.ConfigPlanChecks {
	expected := make([]knownvalue.Check, 0, len(hosts))
	for _, host := range hosts {
		ip, name, _ := strings.Cut(host, "=")
		expected = append(expected, knownvalue.ObjectExact(map[string]knownvalue.Check{
			"ip": knownvalue.StringExact(ip), "name": knownvalue.StringExact(name),
		}))
	}

	return resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{
			plancheck.ExpectResourceAction(hvmResourceName, plancheck.ResourceActionUpdate),
			plancheck.ExpectKnownValue(hvmResourceName, tfjsonpath.New("server").AtMapKey("ssh_hosts_all"), knownvalue.SetExact(expected)),
			plancheck.ExpectKnownValue(hvmResourceName, tfjsonpath.New("cpu_placement_mode"), knownvalue.Null()),
		},
	}
}

// A configured host that the appliance reports first under another of its
// addresses (its sshHost, say, where ssh_hosts gives its internal address) is
// listed in ssh_hosts_all under the configured address, so a rename and a
// removal plan that one entry and apply as planned. A host added to
// ssh_hosts under an address other than the one it is already listed under
// is only waited for; the plan could not know the two are one host, so the
// list is recorded as planned, with a warning, and the next refresh lists
// the host once.
func TestUnitTerraformHVMHostAlternateAddress(t *testing.T) {
	requireTerraform(t)
	cluster.SetHVMHostTimingForTest(t, 50*time.Millisecond)

	appliance := newFakeAppliance(t, hksSingle)
	appliance.hvm = true
	url := appliance.start()
	setSSHHost := func(internal, ssh string) {
		appliance.mu.Lock()
		defer appliance.mu.Unlock()
		for _, worker := range appliance.workers {
			if worker["internalIp"] == internal {
				worker["sshHost"] = ssh
			}
		}
	}
	host4 := `{ name = "host4", ip = "192.0.2.14" }`

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: hvmConfig(url, hvmHosts(1, 2, 3), ""),
				Check:  resource.TestCheckResourceAttr(hvmResourceName, "server.ssh_hosts_all.#", "3"),
			},
			{
				// The appliance now reports host2 first under 198.51.100.12:
				// ssh_hosts_all keeps it under the configured address.
				PreConfig: func() { setSSHHost("192.0.2.12", "198.51.100.12") },
				Config:    hvmConfig(url, hvmHosts(1, 2, 3), ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(hvmResourceName, "server.ssh_hosts_all.#", "3"),
					resource.TestCheckTypeSetElemNestedAttrs(hvmResourceName, "server.ssh_hosts_all.*",
						map[string]string{"ip": "192.0.2.12", "name": "host2"}),
				),
			},
			{
				// Renamed: one entry for the host, under the configured address.
				Config:           strings.Replace(hvmConfig(url, hvmHosts(1, 2, 3), ""), `name = "host2"`, `name = "second"`, 1),
				ConfigPlanChecks: expectHVMInPlaceWithHosts("192.0.2.11=host1", "192.0.2.12=second", "192.0.2.13=host3"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(hvmResourceName, "server.ssh_hosts_all.#", "3"),
					resource.TestCheckTypeSetElemNestedAttrs(hvmResourceName, "server.ssh_hosts_all.*",
						map[string]string{"ip": "192.0.2.12", "name": "second"}),
				),
			},
			{
				// Removed: exactly that host goes, and the plan says so.
				Config:           hvmConfig(url, hvmHosts(1, 3), ""),
				ConfigPlanChecks: expectHVMInPlaceWithHosts("192.0.2.11=host1", "192.0.2.13=host3"),
				Check: resource.ComposeTestCheckFunc(
					appliance.expectWorkers("192.0.2.11,192.0.2.13"),
					resource.TestCheckResourceAttr(hvmResourceName, "server.ssh_hosts_all.#", "2"),
				),
			},
			{
				// A host the appliance lists under 198.51.100.14 is added to
				// ssh_hosts under its internal address: the plan shows the
				// list with the host under both addresses, the apply only
				// waits for it, and the list is recorded as planned.
				PreConfig: func() {
					appliance.addWorker("host4", "198.51.100.14", "provisioned")
					appliance.mu.Lock()
					appliance.workers[len(appliance.workers)-1]["internalIp"] = "192.0.2.14"
					appliance.mu.Unlock()
				},
				Config: hvmConfig(url, hvmHosts(1, 3)+", "+host4, ""),
				ConfigPlanChecks: expectHVMInPlaceWithHosts("192.0.2.11=host1", "192.0.2.13=host3",
					"198.51.100.14=host4", "192.0.2.14=host4"),
				Check: resource.ComposeTestCheckFunc(
					appliance.expectWorkers("192.0.2.11,192.0.2.13,198.51.100.14"),
					resource.TestCheckResourceAttr(hvmResourceName, "server.ssh_hosts_all.#", "4"),
				),
			},
			{
				// The next refresh lists it once, under the configured address.
				Config: hvmConfig(url, hvmHosts(1, 3)+", "+host4, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(hvmResourceName, "server.ssh_hosts_all.#", "3"),
					resource.TestCheckTypeSetElemNestedAttrs(hvmResourceName, "server.ssh_hosts_all.*",
						map[string]string{"ip": "192.0.2.14", "name": "host4"}),
				),
			},
		},
	})
}

// A host whose address comes from another resource is not known when the
// plan is made: the plan is an in-place update with ssh_hosts_all unknown,
// and the apply adds the host once the address is known.
func TestUnitTerraformHVMHostAddressUnknownAtPlan(t *testing.T) {
	requireTerraform(t)
	cluster.SetHVMHostTimingForTest(t, 50*time.Millisecond)

	appliance := newFakeAppliance(t, hksSingle)
	appliance.hvm = true
	url := appliance.start()
	withUnknown := `resource "terraform_data" "host" { input = "192.0.2.13" }` + "\n" +
		hvmConfig(url, hvmHosts(1, 2)+`, { name = "host3", ip = terraform_data.host.output }`, "")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: hvmConfig(url, hvmHosts(1, 2), ""),
				Check:  appliance.expectWorkers("192.0.2.11,192.0.2.12"),
			},
			{
				Config: withUnknown,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(hvmResourceName, plancheck.ResourceActionUpdate),
						plancheck.ExpectUnknownValue(hvmResourceName, tfjsonpath.New("server").AtMapKey("ssh_hosts_all")),
					},
				},
				Check: resource.ComposeTestCheckFunc(
					appliance.expectWorkers("192.0.2.11,192.0.2.12,192.0.2.13"),
					resource.TestCheckResourceAttr(hvmResourceName, "server.ssh_hosts_all.#", "3"),
				),
			},
			{
				Config: withUnknown,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// The guard against discarding the membership belongs to clusters whose
// hosts are managed in place. On an HVM cluster whose layout predates that
// (1.3), dropping ssh_hosts replaces the cluster, as it always did. And
// swapping the typed config_hvm block for the generic config block is an
// update of the record on either layout -- the hosts simply stop being
// managed in place -- not a discarded membership.
func TestUnitTerraformHVMLegacyLayoutKeepsReplacement(t *testing.T) {
	requireTerraform(t)
	planOnly := func(config string, action plancheck.ResourceActionType) resource.TestStep {
		return resource.TestStep{
			Config: config, PlanOnly: true, ExpectNonEmptyPlan: true,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PostApplyPreRefresh: []plancheck.PlanCheck{plancheck.ExpectResourceAction(hvmResourceName, action)},
			},
		}
	}
	// The HVM 2.0 network settings would be refused on a 1.3 layout.
	legacy := func(config string) string {
		config = strings.Replace(config, `    virt_switch_name  = "vswitch0"`+"\n", "", 1)

		return strings.Replace(config, `    dns1              = "192.0.2.53"`+"\n", "", 1)
	}
	generic := func(config string) string {
		return regexp.MustCompile(`(?s)  config_hvm = \{.*?\n  \}`).ReplaceAllString(config,
			`  config = { cpuArch = "x86_64", cpuModel = "host-model" }`)
	}

	t.Run("HVM 1.3", func(t *testing.T) {
		appliance := newFakeAppliance(t, hksSingle)
		appliance.hvm, appliance.hvmLayoutVersion = true, "1.3"
		url := appliance.start()
		base := legacy(hvmConfig(url, hvmHosts(1, 2), ""))
		discarded := strings.Replace(base, "ssh_hosts       = ["+hvmHosts(1, 2)+"]", "ssh_hosts = null", 1)
		changed := legacy(hvmConfig(url, hvmHosts(1, 2, 3), ""))

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
			Steps: []resource.TestStep{
				{Config: base, Check: appliance.expectWorkers("192.0.2.11,192.0.2.12")},
				planOnly(discarded, plancheck.ResourceActionReplace),
				planOnly(changed, plancheck.ResourceActionReplace),
				planOnly(generic(base), plancheck.ResourceActionUpdate),
			},
		})
	})

	t.Run("HVM 2.0", func(t *testing.T) {
		appliance := newFakeAppliance(t, hksSingle)
		appliance.hvm = true
		url := appliance.start()
		base := hvmConfig(url, hvmHosts(1, 2), "")

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
			Steps: []resource.TestStep{
				{Config: base, Check: appliance.expectWorkers("192.0.2.11,192.0.2.12")},
				planOnly(generic(base), plancheck.ResourceActionUpdate),
			},
		})
	})
}

func TestUnitTerraformHVMCannotOmitMembership(t *testing.T) {
	requireTerraform(t)
	for _, wholeServer := range []bool{false, true} {
		t.Run(fmt.Sprint("wholeServer=", wholeServer), func(t *testing.T) {
			appliance := newFakeAppliance(t, hksSingle)
			appliance.hvm = true
			url := appliance.start()
			base := hvmConfig(url, hvmHosts(1, 2), "")
			removed := strings.Replace(base, "ssh_hosts       = ["+hvmHosts(1, 2)+"]", "ssh_hosts = null", 1)
			want := "Cannot discard managed HVM membership"
			if wholeServer {
				removed = regexp.MustCompile(`(?s)  server = \{.*?\n  \}`).ReplaceAllString(base, "  server = null")
				want = "Missing Configuration for Required Attribute"
			}
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
				Steps: []resource.TestStep{
					{Config: base}, {Config: removed, ExpectError: regexp.MustCompile(want)}, {Config: base},
				},
			})
		})
	}
}

// On an SDN-enabled cluster each membership change is followed through: an
// added host is waited for until the SDN plugin has registered it with the
// controller, and a removed host is followed by the plugin's offboarding
// quiet period. Nothing is written while the cluster's SDN is unsettled.
func TestUnitTerraformHVMSDNScaling(t *testing.T) {
	requireTerraform(t)
	cluster.SetHVMHostTimingForTest(t, 50*time.Millisecond)
	cluster.SetHVMSDNTimingForTest(t, 10*time.Second, 500*time.Millisecond)

	appliance := newFakeAppliance(t, hksSingle)
	appliance.hvm, appliance.sdn, appliance.sdnOnboardReads = true, true, 3
	url := appliance.start()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: hvmConfig(url, hvmHosts(1, 2), ""),
				Check:  appliance.expectWorkers("192.0.2.11,192.0.2.12"),
			},
			{
				// The add returns only once the plugin has stamped the host:
				// its record was read more times than the plugin needed.
				Config:           hvmConfig(url, hvmHosts(1, 2, 3), ""),
				ConfigPlanChecks: expectHVMInPlace(),
				Check: resource.ComposeTestCheckFunc(
					appliance.expectWorkers("192.0.2.11,192.0.2.12,192.0.2.13"),
					resource.TestCheckResourceAttr(hvmResourceName, "server.ssh_hosts_all.#", "3"),
					func(*terraform.State) error {
						appliance.mu.Lock()
						defer appliance.mu.Unlock()
						added := appliance.workers[len(appliance.workers)-1]
						id := fmt.Sprint(added["id"])
						if !appliance.sdnRegistered[id] || appliance.sdnReads[id] <= appliance.sdnOnboardReads {
							return fmt.Errorf("host %s: registered=%t after %d reads; the add must wait for the SDN registration",
								id, appliance.sdnRegistered[id], appliance.sdnReads[id])
						}

						return nil
					},
				),
			},
			{
				// Renames do not touch the SDN lifecycle.
				Config:           strings.Replace(hvmConfig(url, hvmHosts(1, 2, 3), ""), `name = "host2"`, `name = "second"`, 1),
				ConfigPlanChecks: expectHVMInPlace(),
			},
			{
				// The removal is followed by the offboarding quiet period:
				// measured from the deletion the fake received, so that the
				// time Terraform spends planning cannot stand in for the wait.
				Config:           hvmConfig(url, hvmHosts(1, 2), ""),
				ConfigPlanChecks: expectHVMInPlace(),
				Check: resource.ComposeTestCheckFunc(
					appliance.expectWorkers("192.0.2.11,192.0.2.12"),
					func(*terraform.State) error {
						appliance.mu.Lock()
						defer appliance.mu.Unlock()
						if fmt.Sprint(appliance.removed) != "[192.0.2.13]" {
							return fmt.Errorf("removed = %v, want [192.0.2.13]", appliance.removed)
						}
						if since := time.Since(appliance.removedAt); since < 500*time.Millisecond {
							return fmt.Errorf("the apply returned %s after the deletion, before the SDN offboarding quiet period", since)
						}

						return nil
					},
				),
			},
		},
	})
}

// A host that left the cluster outside Terraform -- a removal approved in
// Morpheus after the apply that requested it, or one made by hand -- may
// still be offboarding when the next apply runs. The refresh notices the
// departure, and on an SDN cluster the next membership change waits the
// offboarding quiet period, counted from that refresh, before it touches the
// cluster. The notice outlives a refresh-only apply: once the state itself
// reflects the departure, a later refresh finds nothing new and must keep
// it until a membership change has settled it.
func TestUnitTerraformHVMSDNDepartureSettles(t *testing.T) {
	requireTerraform(t)
	const grace = 2 * time.Second
	// addedAfterRefresh checks that the newest add arrived no sooner than the
	// quiet period after the refresh that noticed the departure.
	addedAfterRefresh := func(appliance *fakeAppliance) resource.TestCheckFunc {
		return func(*terraform.State) error {
			appliance.mu.Lock()
			defer appliance.mu.Unlock()
			if appliance.listedAfterDrop.IsZero() {
				return errors.New("the inventory was never read after the drop")
			}
			if added := appliance.addedAt[len(appliance.addedAt)-1].Sub(appliance.listedAfterDrop); added < grace {
				return fmt.Errorf("the host was added %s after the refresh that noticed the departure, within the quiet period", added)
			}

			return nil
		}
	}

	t.Run("noticed and settled in one apply", func(t *testing.T) {
		cluster.SetHVMHostTimingForTest(t, 50*time.Millisecond)
		cluster.SetHVMSDNTimingForTest(t, 10*time.Second, grace)
		appliance := newFakeAppliance(t, hksSingle)
		appliance.hvm, appliance.sdn, appliance.sdnOnboardReads = true, true, 1
		url := appliance.start()

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
			Steps: []resource.TestStep{
				{
					Config: hvmConfig(url, hvmHosts(1, 2), ""),
					Check:  appliance.expectWorkers("192.0.2.11,192.0.2.12"),
				},
				{
					// host2 is gone by the time the refresh runs, and host3 is
					// added in the same apply: not before host2's quiet period.
					PreConfig:        func() { appliance.dropWorker("192.0.2.12") },
					Config:           hvmConfig(url, hvmHosts(1, 3), ""),
					ConfigPlanChecks: expectHVMInPlace(),
					Check: resource.ComposeTestCheckFunc(
						appliance.expectWorkers("192.0.2.11,192.0.2.13"),
						addedAfterRefresh(appliance),
					),
				},
			},
		})
	})

	t.Run("noticed by a refresh-only apply", func(t *testing.T) {
		cluster.SetHVMHostTimingForTest(t, 50*time.Millisecond)
		cluster.SetHVMSDNTimingForTest(t, 10*time.Second, grace)
		appliance := newFakeAppliance(t, hksSingle)
		appliance.hvm, appliance.sdn, appliance.sdnOnboardReads = true, true, 1
		url := appliance.start()

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
			Steps: []resource.TestStep{
				{
					Config: hvmConfig(url, hvmHosts(1, 2), ""),
					Check:  appliance.expectWorkers("192.0.2.11,192.0.2.12"),
				},
				{
					// The refresh-only apply records the departure in state;
					// the configuration still lists host2, so a plan is not empty.
					PreConfig:          func() { appliance.dropWorker("192.0.2.12") },
					RefreshState:       true,
					ExpectNonEmptyPlan: true,
				},
				{
					// This apply's refresh finds no further departure; the
					// notice must still hold the add back.
					Config:           hvmConfig(url, hvmHosts(1, 3), ""),
					ConfigPlanChecks: expectHVMInPlace(),
					Check: resource.ComposeTestCheckFunc(
						appliance.expectWorkers("192.0.2.11,192.0.2.13"),
						addedAfterRefresh(appliance),
					),
				},
			},
		})
	})
}

// An added host whose SDN onboarding does not complete fails the apply; the
// host stays in the cluster, and the cluster's membership is frozen until
// an operator has recovered the host with the SDN plugin.
func TestUnitTerraformHVMSDNOnboardingFailure(t *testing.T) {
	requireTerraform(t)
	for _, tc := range []struct {
		name      string
		configure func(*fakeAppliance)
		expect    string
	}{
		{"timeout", func(f *fakeAppliance) { f.sdnOnboardFails = true }, `did not register the host`},
		{"preflight alarm", func(f *fakeAppliance) { f.sdnPreflightAlarm = true }, `Pre-flight Failure on host3`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cluster.SetHVMHostTimingForTest(t, 50*time.Millisecond)
			cluster.SetHVMSDNTimingForTest(t, 2*time.Second, 100*time.Millisecond)
			appliance := newFakeAppliance(t, hksSingle)
			appliance.hvm, appliance.sdn = true, true
			tc.configure(appliance)
			url := appliance.start()

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
				Steps: []resource.TestStep{
					{Config: hvmConfig(url, hvmHosts(1, 2), "")},
					{
						Config:      hvmConfig(url, hvmHosts(1, 2, 3), ""),
						ExpectError: regexp.MustCompile(`HVM host added but its SDN onboarding did not complete(?s:.*)` + tc.expect),
					},
					{
						// The host is in the cluster but unregistered: no further
						// membership change until it is recovered.
						Config:      hvmConfig(url, hvmHosts(1, 2, 3), ""),
						ExpectError: regexp.MustCompile(`is not fully registered with the cluster's SDN controller`),
					},
					{
						// Recovered with the SDN plugin, the retried apply only waits.
						PreConfig: func() { appliance.registerSDNHost("192.0.2.13") },
						Config:    hvmConfig(url, hvmHosts(1, 2, 3), ""),
						Check: resource.ComposeTestCheckFunc(
							appliance.expectWorkers("192.0.2.11,192.0.2.12,192.0.2.13"),
							func(*terraform.State) error {
								if len(appliance.added) != 1 {
									return fmt.Errorf("the host was added %d times, want once", len(appliance.added))
								}

								return nil
							},
						),
					},
				},
			})
		})
	}
}

// Membership does not change while the cluster's SDN is unsettled: a plugin
// operation in progress, an association without registered hosts, or SDN
// state left on a cluster that is not SDN-enabled.
func TestUnitTerraformHVMSDNUnsettledRefused(t *testing.T) {
	requireTerraform(t)
	for _, tc := range []struct {
		name     string
		sdn      bool
		unsettle func(map[string]any)
	}{
		{"operation in progress", true, func(config map[string]any) { config["cn2Operation"] = "upgrade" }},
		{"onboarding the cluster", true, func(config map[string]any) { config["cn2Status"] = "provisioning" }},
		{"enabled with unregistered hosts", false, func(config map[string]any) {
			config["cn2Status"], config["cn2NetworkServerId"] = "enabled", "7"
		}},
		{"stale association", false, func(config map[string]any) { config["cn2NetworkServerId"] = "7" }},
	} {
		for _, operation := range []string{"add", "remove"} {
			t.Run(tc.name+"/"+operation, func(t *testing.T) {
				cluster.SetHVMHostTimingForTest(t, 50*time.Millisecond)
				appliance := newFakeAppliance(t, hksSingle)
				appliance.hvm, appliance.sdn = true, tc.sdn
				url := appliance.start()
				base := hvmConfig(url, hvmHosts(1, 2), "")
				changed := hvmConfig(url, hvmHosts(1, 2, 3), "")
				if operation == "remove" {
					changed = hvmConfig(url, hvmHosts(1), "")
				}
				resource.UnitTest(t, resource.TestCase{
					ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
					Steps: []resource.TestStep{
						{Config: base},
						{
							PreConfig: func() {
								appliance.mu.Lock()
								defer appliance.mu.Unlock()
								tc.unsettle(appliance.cluster["config"].(map[string]any))
							},
							Config:      changed,
							ExpectError: regexp.MustCompile(`HVM membership cannot change while the cluster's SDN is unsettled`),
						},
						{
							PreConfig: func() {
								appliance.mu.Lock()
								defer appliance.mu.Unlock()
								config := appliance.cluster["config"].(map[string]any)
								delete(config, "cn2Operation")
								if tc.sdn {
									config["cn2Status"] = "enabled"
								} else {
									delete(config, "cn2Status")
									delete(config, "cn2NetworkServerId")
								}
							},
							Config: base,
						},
					},
				})
				if len(appliance.added) != 0 || len(appliance.removed) != 0 {
					t.Fatalf("an unsettled SDN cluster had its membership changed: added=%d removed=%d",
						len(appliance.added), len(appliance.removed))
				}
			})
		}
	}
}
