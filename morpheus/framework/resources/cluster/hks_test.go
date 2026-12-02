// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/cluster"
	sdkv2morpheus "github.com/HPE/terraform-provider-hpe/morpheus/sdkv2"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers/capabilities"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers/skip"
	testsweep "github.com/HPE/terraform-provider-hpe/morpheus/testhelpers/sweep"
	"github.com/HPE/terraform-provider-hpe/provider/adapter"
)

// These tests run the provider through Terraform against a fake Morpheus
// appliance. They never connect to Morpheus or touch real machines. The one
// exception is TestAccMorpheusClusterResourceHKSExampleOk, which is opt-in.

const hksResourceName = "hpe_morpheus_cluster.test"

// TestAccMorpheusClusterResourceHKSExampleOk installs HKS on real machines
// with the documented example, then scales the workers up and down in place.
// It needs machines that are free to use, so besides RUN_SKIPPED_BY_DEFAULT
// it runs only when these are set:
//
//	TF_ACC_HKS_LAYOUT_ID       a Manual HKS layout
//	TF_ACC_HKS_MASTER_HOSTS    comma-separated, as many as the layout needs
//	TF_ACC_HKS_WORKER_HOSTS    comma-separated, one more than the layout's
//	                           worker count (four for the standard and HA
//	                           layouts, two for the Hybrid ones): the cluster
//	                           is created with all but the last, which is
//	                           then added and removed
//	TF_ACC_HKS_SSH_USERNAME
//	TF_ACC_HKS_KEY_PAIR_NAME
//
// Optional: TF_ACC_HKS_CLOUD_NAME (default "hvm"), TF_ACC_HKS_GROUP_NAME
// (default "HVM"), TF_ACC_HKS_VIP_ADDRESS and TF_ACC_HKS_VIP_POOL_ID (Hybrid
// HA layouts), and TF_ACC_HKS_IMAGE_SERVER=true (Hybrid layouts).
func TestAccMorpheusClusterResourceHKSExampleOk(t *testing.T) {
	capabilities.MustHaveOrSkip(t, capabilities.All)

	if skip.SkipByDefault(t) {
		t.Log("Skipping test not opted in via RUN_SKIPPED_BY_DEFAULT")

		return
	}

	defer testhelpers.RecordResult(t)

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}

	env := map[string]string{}
	for _, name := range []string{
		"TF_ACC_HKS_LAYOUT_ID", "TF_ACC_HKS_MASTER_HOSTS", "TF_ACC_HKS_WORKER_HOSTS",
		"TF_ACC_HKS_SSH_USERNAME", "TF_ACC_HKS_KEY_PAIR_NAME",
	} {
		if env[name] = os.Getenv(name); env[name] == "" {
			t.Skipf("%s is not set; this test needs existing machines", name)
		}
	}

	workers := strings.Split(env["TF_ACC_HKS_WORKER_HOSTS"], ",")
	if len(workers) < 2 {
		t.Skip("TF_ACC_HKS_WORKER_HOSTS needs one worker more than the layout's count, to test scaling")
	}

	cloudName := cmp.Or(os.Getenv("TF_ACC_HKS_CLOUD_NAME"), "hvm")
	groupName := cmp.Or(os.Getenv("TF_ACC_HKS_GROUP_NAME"), "HVM")
	// The cluster's name becomes its nodes' hostnames, so it is lower case;
	// the cluster sweeper matches the lower-cased test prefix as well.
	name := strings.ToLower(acctest.RandomWithPrefix(testsweep.TestResourcePrefix + "hks"))

	dataSources := fmt.Sprintf(`
data "hpe_morpheus_cloud" "test" {
  name = %q
}

data "hpe_morpheus_group" "test" {
  name = %q
}

data "hpe_morpheus_key_pair" "test" {
  name = %q
}

data "hpe_morpheus_service_plan" "test" {
  name                = "Default Manual"
  provision_type_code = "manual"
}
`, cloudName, groupName, env["TF_ACC_HKS_KEY_PAIR_NAME"])

	config := func(workers []string) string {
		resourceConfig, err := cluster.RenderClusterHKSConfig(t, map[string]string{
			"Name":               name,
			"CloudId":            "data.hpe_morpheus_cloud.test.id",
			"GroupId":            "data.hpe_morpheus_group.test.id",
			"LayoutId":           env["TF_ACC_HKS_LAYOUT_ID"],
			"MasterHosts":        hostList(env["TF_ACC_HKS_MASTER_HOSTS"]),
			"WorkerHosts":        hostList(strings.Join(workers, ",")),
			"ImageServerEnabled": os.Getenv("TF_ACC_HKS_IMAGE_SERVER"),
			"VipAddress":         os.Getenv("TF_ACC_HKS_VIP_ADDRESS"),
			"VipPoolId":          os.Getenv("TF_ACC_HKS_VIP_POOL_ID"),
			"ServicePlanId":      "data.hpe_morpheus_service_plan.test.id",
			"SshUsername":        env["TF_ACC_HKS_SSH_USERNAME"],
			"SshKeyPairId":       "data.hpe_morpheus_key_pair.test.id",
		})
		if err != nil {
			t.Fatal(err)
		}

		return testhelpers.ProviderBlock() + dataSources + resourceConfig
	}

	const resourceName = "hpe_morpheus_cluster.example_hks"

	initial := workers[:len(workers)-1]
	inPlace := resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(resourceName, plancheck.ResourceActionUpdate)},
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), sdkv2morpheus.Provider()),
		Steps: []resource.TestStep{
			{
				Config: config(initial),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "name", name),
					resource.TestCheckResourceAttr(resourceName, "cluster_type_code", "kubernetes-cluster"),
					resource.TestCheckResourceAttr(resourceName, "config_hks.manual.worker_hosts.#",
						fmt.Sprint(len(initial))),
				),
			},
			{
				// Scale up: add the last worker in place.
				Config:           config(workers),
				ConfigPlanChecks: inPlace,
				Check: resource.TestCheckResourceAttr(resourceName, "config_hks.manual.worker_hosts.#",
					fmt.Sprint(len(workers))),
			},
			{
				// Scale down: remove it again.
				Config:           config(initial),
				ConfigPlanChecks: inPlace,
				Check: resource.TestCheckResourceAttr(resourceName, "config_hks.manual.worker_hosts.#",
					fmt.Sprint(len(initial))),
			},
			{
				Config:             config(initial),
				ExpectNonEmptyPlan: false,
				PlanOnly:           true,
			},
		},
	})
}

// hksLayoutCase is one of the four kinds of HKS Manual layout.
type hksLayoutCase struct {
	kind        string // testdata/hks_layout_<kind>.json
	id          int
	masters     int
	workers     int  // the layout's worker count, required to create a cluster
	lb          bool // takes an API load balancer
	imageServer bool // supports offline installation
}

var (
	hksSingle   = hksLayoutCase{kind: "single", id: 162, masters: 1, workers: 3}
	hksHA       = hksLayoutCase{kind: "ha", id: 163, masters: 3, workers: 3}
	hksHybrid   = hksLayoutCase{kind: "hybrid", id: 325, masters: 1, workers: 1, imageServer: true}
	hksHybridHA = hksLayoutCase{kind: "hybrid_ha", id: 146, masters: 3, workers: 1, lb: true, imageServer: true}
)

// hksWorkerHosts returns n worker addresses, 192.0.2.21 onwards, comma-separated.
func hksWorkerHosts(n int) string {
	hosts := make([]string, 0, n)
	for i := range n {
		hosts = append(hosts, fmt.Sprintf("192.0.2.%d", 21+i))
	}

	return strings.Join(hosts, ",")
}

// TestUnitTerraformHKSLifecycle creates each kind of layout, renames it in
// place, swaps a worker in place, and plans a replacement for a master change.
func TestUnitTerraformHKSLifecycle(t *testing.T) {
	requireTerraform(t)

	for _, layout := range []hksLayoutCase{hksSingle, hksHA, hksHybrid, hksHybridHA} {
		t.Run(layout.kind, func(t *testing.T) {
			appliance := newFakeAppliance(t, layout)
			url := appliance.start()

			// The layout's complement of workers, then the last one replaced.
			workers := hksWorkerHosts(layout.workers)
			last := fmt.Sprintf("192.0.2.%d", 20+layout.workers)
			swapped := strings.Replace(workers, last, "192.0.2.29", 1)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
				Steps: []resource.TestStep{
					{
						Config: hksConfig(url, layout, "hks-test", "test cluster", workers),
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(hksResourceName, "id", "42"),
							resource.TestCheckResourceAttr(hksResourceName, "cluster_type_code", "kubernetes-cluster"),
							resource.TestCheckResourceAttr(hksResourceName, "service_url", "https://192.0.2.10:6443"),
							resource.TestCheckResourceAttr(hksResourceName, "config_hks.image_server_enabled",
								fmt.Sprint(layout.imageServer)),
						),
					},
					{
						// A rename leaves the workers alone, and the plan says so:
						// worker_hosts_all is kept, not "known after apply".
						Config:           hksConfig(url, layout, "renamed", "", workers),
						ConfigPlanChecks: expectInPlaceWithWorkers(workers),
						Check:            resource.TestCheckNoResourceAttr(hksResourceName, "description"),
					},
					{
						// Replacing a worker's address swaps that worker in place.
						Config:           hksConfig(url, layout, "renamed", "", swapped),
						ConfigPlanChecks: expectInPlaceWithWorkers(swapped),
						Check:            appliance.expectWorkers(swapped),
					},
					{
						// Any other bootstrap change, such as a master address, replaces the
						// cluster, and the replacement's computed values are not taken from
						// the prior state: Terraform plans the replacement with no prior state.
						Config: strings.Replace(hksConfig(url, layout, "renamed", "", swapped),
							`"192.0.2.11"`, `"192.0.2.19"`, 1),
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{
								plancheck.ExpectResourceAction(hksResourceName, plancheck.ResourceActionDestroyBeforeCreate),
								plancheck.ExpectUnknownValue(hksResourceName, tfjsonpath.New("cpu_placement_mode")),
								plancheck.ExpectUnknownValue(hksResourceName,
									tfjsonpath.New("config_hks").AtMapKey("manual").AtMapKey("worker_hosts_all")),
							},
						},
					},
				},
			})
		})
	}
}

// TestUnitTerraformHKSWorkerChanges covers in-place scaling: removing a
// specific worker, adding one, re-adding a worker removed outside Terraform,
// and a failed add.
func TestUnitTerraformHKSWorkerChanges(t *testing.T) {
	requireTerraform(t)

	appliance := newFakeAppliance(t, hksSingle)
	url := appliance.start()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: hksConfig(url, hksSingle, "hks", "test", "192.0.2.21,192.0.2.22,192.0.2.23,192.0.2.24"),
				Check:  appliance.expectWorkers("192.0.2.21,192.0.2.22,192.0.2.23,192.0.2.24"),
			},
			{
				// Remove a middle worker: exactly that node goes, and the plan
				// says so, in worker_hosts_all too.
				Config:           hksConfig(url, hksSingle, "hks", "test", "192.0.2.21,192.0.2.23,192.0.2.24"),
				ConfigPlanChecks: expectInPlaceWithWorkers("192.0.2.21,192.0.2.23,192.0.2.24"),
				Check: resource.ComposeTestCheckFunc(
					appliance.expectWorkers("192.0.2.21,192.0.2.23,192.0.2.24"),
					func(*terraform.State) error {
						if fmt.Sprint(appliance.removed) != "[192.0.2.22]" {
							return fmt.Errorf("removed = %v, want [192.0.2.22]", appliance.removed)
						}

						return nil
					},
				),
			},
			{
				// Add a worker: it uses the cluster's SSH settings and the next name.
				Config:           hksConfig(url, hksSingle, "hks", "test", "192.0.2.21,192.0.2.23,192.0.2.24,192.0.2.25"),
				ConfigPlanChecks: expectInPlaceWithWorkers("192.0.2.21,192.0.2.23,192.0.2.24,192.0.2.25"),
				Check: resource.ComposeTestCheckFunc(
					appliance.expectWorkers("192.0.2.21,192.0.2.23,192.0.2.24,192.0.2.25"),
					func(*terraform.State) error {
						added := appliance.added[len(appliance.added)-1]
						keyPair, _ := added["sshKeyPair"].(map[string]any)
						serverType, _ := added["serverType"].(map[string]any)

						switch {
						case added["sshHost"] != "192.0.2.25":
							return fmt.Errorf("sshHost = %v", added["sshHost"])
						case added["name"] != "hks-worker-5":
							return fmt.Errorf("name = %v, want hks-worker-5 (after the highest existing index)", added["name"])
						case fmt.Sprint(serverType["id"]) != "60":
							return fmt.Errorf("serverType = %v, want the layout's worker type 60", serverType)
						case fmt.Sprint(keyPair["id"]) != "1":
							return fmt.Errorf("sshKeyPair = %v, want the cluster key pair 1", added["sshKeyPair"])
						case added["sshUsername"] != "ubuntu" || added["lvmEnabled"] != "off":
							return fmt.Errorf("worker server options do not match the cluster: %v", added)
						}

						return nil
					},
				),
			},
			{
				// A worker removed outside Terraform shows as drift and is re-added.
				PreConfig:        func() { appliance.dropWorker("192.0.2.23") },
				Config:           hksConfig(url, hksSingle, "hks", "test", "192.0.2.21,192.0.2.23,192.0.2.24,192.0.2.25"),
				ConfigPlanChecks: expectInPlaceWithWorkers("192.0.2.21,192.0.2.23,192.0.2.24,192.0.2.25"),
				Check:            appliance.expectWorkers("192.0.2.21,192.0.2.24,192.0.2.25,192.0.2.23"),
			},
			{
				// The appliance's own reason, from the cluster's history, comes with it.
				PreConfig:   func() { appliance.failHost = "192.0.2.26" },
				Config:      hksConfig(url, hksSingle, "hks", "test", "192.0.2.21,192.0.2.23,192.0.2.24,192.0.2.25,192.0.2.26"),
				ExpectError: regexp.MustCompile(`(?s)reached status failed.*failed\s+history entry`),
			},
			{
				// Morpheus still lists the failed worker at that address: the
				// retried apply refuses it rather than counting it as present.
				Config:      hksConfig(url, hksSingle, "hks", "test", "192.0.2.21,192.0.2.23,192.0.2.24,192.0.2.25,192.0.2.26"),
				ExpectError: regexp.MustCompile(`Worker is in a failed state`),
			},
			{
				// Once the failed worker is removed in Morpheus, the retry adds the host again.
				PreConfig: func() {
					appliance.dropWorker("192.0.2.26")
					appliance.failHost = ""
				},
				Config:           hksConfig(url, hksSingle, "hks", "test", "192.0.2.21,192.0.2.23,192.0.2.24,192.0.2.25,192.0.2.26"),
				ConfigPlanChecks: expectInPlace(),
				Check:            appliance.expectWorkers("192.0.2.21,192.0.2.24,192.0.2.25,192.0.2.23,192.0.2.26"),
			},
		},
	})
}

// After an apply, the read that records the cluster's workers can fail. Then
// worker_hosts_all is recorded as what was planned (after a create, where
// nothing was, the configured worker_hosts), with a warning, and the next
// refresh reads the appliance's workers. The failure is armed to land on
// exactly that read: the one after the list that satisfied the create wait or
// the add-worker wait. An unmanaged worker makes the appliance's list one
// longer than the configured one, so the recorded count tells which list was
// used.
func TestUnitTerraformHKSWorkerListUnreadableAfterApply(t *testing.T) {
	requireTerraform(t)

	appliance := newFakeAppliance(t, hksSingle)
	appliance.unmanagedWorkerAtCreate = "192.0.2.30"
	url := appliance.start()
	workers := "192.0.2.21,192.0.2.22,192.0.2.23"

	// The armed failure must have been consumed by the read after the apply:
	// the list before it was served, and none after it had failed.
	consumedAfterReadyList := func(*terraform.State) error {
		appliance.mu.Lock()
		defer appliance.mu.Unlock()

		if appliance.workerListFailures != 0 || appliance.failWorkerListAfterReady {
			return errors.New("the apply did not read the worker list after the wait")
		}
		outcomes := appliance.workerListOutcomes
		failed := slices.Index(outcomes, "fail")
		if failed < 1 || outcomes[failed-1] != "ok" || slices.Contains(outcomes[failed+1:], "fail") {
			return fmt.Errorf("worker list outcomes = %v, want one failure right after a successful list", outcomes)
		}

		return nil
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				// The create wait is satisfied by the first list; the read fails.
				PreConfig: func() { appliance.failWorkerListAfterReady = true },
				Config:    hksConfig(url, hksSingle, "hks", "test", workers),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(hksResourceName, "config_hks.manual.worker_hosts.#", "3"),
					// The configured set, not the appliance's four.
					resource.TestCheckResourceAttr(hksResourceName, "config_hks.manual.worker_hosts_all.#", "3"),
					consumedAfterReadyList,
				),
			},
			{
				// The next refresh reads the appliance's workers, unmanaged one
				// included; nothing is planned.
				PreConfig: func() { appliance.workerListOutcomes = nil },
				Config:    hksConfig(url, hksSingle, "hks", "test", workers),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(hksResourceName, "config_hks.manual.worker_hosts.#", "3"),
					resource.TestCheckResourceAttr(hksResourceName, "config_hks.manual.worker_hosts_all.#", "4"),
				),
			},
			{
				// The same after an in-place worker change: the add-worker wait
				// is satisfied by the list that shows the new worker ready; the
				// read after it fails. The plan knew worker_hosts_all (the
				// recorded four plus the added worker, the unmanaged one kept),
				// and that is what is recorded.
				PreConfig: func() {
					appliance.workerListOutcomes = nil
					appliance.failWorkerListAfterAdd = true
				},
				Config:           hksConfig(url, hksSingle, "hks", "test", "192.0.2.21,192.0.2.22,192.0.2.23,192.0.2.24"),
				ConfigPlanChecks: expectInPlaceWithWorkers("192.0.2.21,192.0.2.22,192.0.2.23,192.0.2.30,192.0.2.24"),
				Check: resource.ComposeTestCheckFunc(
					appliance.expectWorkers("192.0.2.21,192.0.2.22,192.0.2.23,192.0.2.30,192.0.2.24"),
					resource.TestCheckResourceAttr(hksResourceName, "config_hks.manual.worker_hosts.#", "4"),
					resource.TestCheckResourceAttr(hksResourceName, "config_hks.manual.worker_hosts_all.#", "5"),
					consumedAfterReadyList,
				),
			},
			{
				// The recorded fallback must not plan anything on the next refresh.
				Config: hksConfig(url, hksSingle, "hks", "test", "192.0.2.21,192.0.2.22,192.0.2.23,192.0.2.24"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.TestCheckResourceAttr(hksResourceName, "config_hks.manual.worker_hosts_all.#", "5"),
			},
		},
	})
}

// A worker added outside Terraform is left alone by default and reported;
// with remove_unmanaged_nodes it is removed, after a plan that shows it, and
// an apply that would both add and remove workers is refused.
func TestUnitTerraformHKSUnmanagedWorkers(t *testing.T) {
	requireTerraform(t)

	appliance := newFakeAppliance(t, hksSingle)
	url := appliance.start()

	base := hksConfig(url, hksSingle, "hks", "test", "192.0.2.21,192.0.2.22,192.0.2.23")
	authoritative := strings.Replace(base, "  config_hks = {", "  remove_unmanaged_nodes = true\n  config_hks = {", 1)
	grown := strings.Replace(authoritative, `"192.0.2.23"`, `"192.0.2.23", "192.0.2.24"`, 1)

	noRemovals := func(*terraform.State) error {
		if len(appliance.removed) != 0 {
			return fmt.Errorf("removed = %v, want nothing removed", appliance.removed)
		}

		return nil
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: base,
				Check:  appliance.expectWorkers("192.0.2.21,192.0.2.22,192.0.2.23"),
			},
			{
				// By default the worker is not in worker_hosts, is in
				// worker_hosts_all, and nothing is planned or removed.
				PreConfig: func() { appliance.addUnmanagedWorker("192.0.2.30") },
				Config:    base,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(hksResourceName, "config_hks.manual.worker_hosts.#", "3"),
					resource.TestCheckResourceAttr(hksResourceName, "config_hks.manual.worker_hosts_all.#", "4"),
					resource.TestCheckTypeSetElemAttr(hksResourceName, "config_hks.manual.worker_hosts_all.*", "192.0.2.30"),
					appliance.expectWorkers("192.0.2.21,192.0.2.22,192.0.2.23,192.0.2.30"),
					noRemovals,
				),
			},
			{
				// Turning remove_unmanaged_nodes on removes nothing by itself: the
				// read after the apply records the worker in worker_hosts, so the
				// plan that follows shows its removal before it happens.
				Config:             authoritative,
				ConfigPlanChecks:   expectInPlace(),
				ExpectNonEmptyPlan: true,
				Check: resource.ComposeTestCheckFunc(
					appliance.expectWorkers("192.0.2.21,192.0.2.22,192.0.2.23,192.0.2.30"),
					noRemovals,
				),
			},
			{
				// That apply drains and removes it.
				Config:           authoritative,
				ConfigPlanChecks: expectInPlace(),
				Check: resource.ComposeTestCheckFunc(
					appliance.expectWorkers("192.0.2.21,192.0.2.22,192.0.2.23"),
					func(*terraform.State) error {
						if fmt.Sprint(appliance.removed) != "[192.0.2.30]" {
							return fmt.Errorf("removed = %v, want [192.0.2.30]", appliance.removed)
						}

						return nil
					},
					resource.TestCheckResourceAttr(hksResourceName, "config_hks.manual.worker_hosts_all.#", "3"),
				),
			},
			{
				// With the set authoritative, a host to add alongside a worker to
				// remove is refused: the removal could be the added host under
				// another address.
				PreConfig:   func() { appliance.addUnmanagedWorker("192.0.2.31") },
				Config:      grown,
				ExpectError: regexp.MustCompile(`Workers to add and to remove in one apply`),
			},
		},
	})
}

// Morpheus can accept a worker's removal, drain the node and then not remove
// it (it deletes the Kubernetes node under a name it has not recorded yet for
// a worker added since the last sync). The removal is issued again after a
// while and succeeds once the appliance has caught up.
func TestUnitTerraformHKSWorkerRemovalReissued(t *testing.T) {
	requireTerraform(t)
	cluster.SetHKSWorkerTimingForTest(t, 50*time.Millisecond, 400*time.Millisecond, 5)

	appliance := newFakeAppliance(t, hksSingle)
	url := appliance.start()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: hksConfig(url, hksSingle, "hks", "test", hksWorkerHosts(4)),
				Check:  appliance.expectWorkers(hksWorkerHosts(4)),
			},
			{
				// The first removal only drains; the second removes.
				PreConfig:        func() { appliance.drainOnly = 1; appliance.deleteCalls = 0 },
				Config:           hksConfig(url, hksSingle, "hks", "test", hksWorkerHosts(3)),
				ConfigPlanChecks: expectInPlace(),
				Check: resource.ComposeTestCheckFunc(
					appliance.expectWorkers(hksWorkerHosts(3)),
					func(*terraform.State) error {
						if appliance.deleteCalls != 2 || fmt.Sprint(appliance.removed) != "[192.0.2.24]" {
							return fmt.Errorf("deleteCalls = %d, removed = %v; want the removal issued twice and 192.0.2.24 removed",
								appliance.deleteCalls, appliance.removed)
						}

						return nil
					},
				),
			},
		},
	})
}

// drainOutlivesRetries is how many retry windows the fake's drain spans in
// the removal tests. The fake advances a removal by history reads, and the
// provider reads the history once per retry window, so the count is exact
// whatever the poll and retry durations are: without the hold, the removal
// would be issued this many more times while the job runs.
const drainOutlivesRetries = 3

// The appliance runs a removal as a queued job whose drain alone may take
// minutes; the worker stays listed, with a running drainNode process in the
// cluster's history, until the job deletes it. The retry must wait for that
// job rather than put a second, concurrent removal under it.
func TestUnitTerraformHKSWorkerRemovalWaitsForTheDrain(t *testing.T) {
	requireTerraform(t)
	cluster.SetHKSWorkerTimingForTest(t, 50*time.Millisecond, 150*time.Millisecond, 5)

	appliance := newFakeAppliance(t, hksSingle)
	appliance.drainReads = drainOutlivesRetries
	url := appliance.start()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: hksConfig(url, hksSingle, "hks", "test", hksWorkerHosts(4)),
				Check:  appliance.expectWorkers(hksWorkerHosts(4)),
			},
			{
				Config:           hksConfig(url, hksSingle, "hks", "test", hksWorkerHosts(3)),
				ConfigPlanChecks: expectInPlace(),
				Check: resource.ComposeTestCheckFunc(
					appliance.expectWorkers(hksWorkerHosts(3)),
					func(*terraform.State) error {
						if appliance.deleteCalls != 1 || fmt.Sprint(appliance.removed) != "[192.0.2.24]" {
							return fmt.Errorf("deleteCalls = %d, removed = %v; want one removal issued and followed to its end",
								appliance.deleteCalls, appliance.removed)
						}

						return nil
					},
				),
			},
		},
	})
}

// A removal already running when the apply starts (a previous apply's, cut
// short) is adopted: the worker it is removing is not requested again.
func TestUnitTerraformHKSWorkerRemovalAdopted(t *testing.T) {
	requireTerraform(t)
	cluster.SetHKSWorkerTimingForTest(t, 50*time.Millisecond, 150*time.Millisecond, 5)

	appliance := newFakeAppliance(t, hksSingle)
	appliance.drainReads = drainOutlivesRetries
	url := appliance.start()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: hksConfig(url, hksSingle, "hks", "test", hksWorkerHosts(4)),
				Check:  appliance.expectWorkers(hksWorkerHosts(4)),
			},
			{
				PreConfig: func() {
					appliance.startWorkerRemoval("192.0.2.24")
					appliance.deleteCalls = 0
				},
				Config:           hksConfig(url, hksSingle, "hks", "test", hksWorkerHosts(3)),
				ConfigPlanChecks: expectInPlace(),
				Check: resource.ComposeTestCheckFunc(
					appliance.expectWorkers(hksWorkerHosts(3)),
					func(*terraform.State) error {
						if appliance.deleteCalls != 0 || fmt.Sprint(appliance.removed) != "[192.0.2.24]" {
							return fmt.Errorf("deleteCalls = %d, removed = %v; the running removal must be adopted, not re-requested",
								appliance.deleteCalls, appliance.removed)
						}

						return nil
					},
				),
			},
		},
	})
}

// A removal process stuck in the cluster's history must not park the retry
// forever: past the hold limit the removal is issued again, and the attempts
// still run out with the observed state.
func TestUnitTerraformHKSWorkerRemovalStuckProcess(t *testing.T) {
	requireTerraform(t)
	cluster.SetHKSWorkerTimingForTest(t, 50*time.Millisecond, 150*time.Millisecond, 2)
	cluster.SetHKSWorkerRemoveHoldForTest(t, 400*time.Millisecond)

	appliance := newFakeAppliance(t, hksSingle)
	appliance.stuckRemoval = true
	url := appliance.start()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: hksConfig(url, hksSingle, "hks", "test", hksWorkerHosts(4)),
			},
			{
				PreConfig: func() { appliance.deleteCalls = 0 },
				Config:    hksConfig(url, hksSingle, "hks", "test", hksWorkerHosts(3)),
				// The report names the drain still running, with what the
				// appliance recorded for it.
				ExpectError: regexp.MustCompile(`(?s)accepted\s+the\s+removal\s+2\s+times.*drainNode\s+\(status\s+running\):\s+` +
					`Warning:\s+ignoring\s+DaemonSet`),
			},
		},
	})
	if appliance.deleteCalls != 2 {
		t.Fatalf("deleteCalls = %d; the hold limit must let the retry proceed past a stuck process", appliance.deleteCalls)
	}
}

// The plan promises worker_hosts_all (see hksWorkerHostsAllPlan). A worker
// that joins the cluster outside Terraform between the plan and the apply's
// read-back is not the provider's doing: the apply records the planned list,
// with a warning, rather than ending in Terraform's "inconsistent result",
// and the next refresh reports the joiner.
func TestUnitTerraformHKSWorkerJoinsDuringApply(t *testing.T) {
	requireTerraform(t)

	appliance := newFakeAppliance(t, hksSingle)
	url := appliance.start()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: hksConfig(url, hksSingle, "hks", "test", hksWorkerHosts(3)),
				Check:  appliance.expectWorkers(hksWorkerHosts(3)),
			},
			{
				PreConfig:        func() { appliance.joinDuringApply = "192.0.2.40" },
				Config:           hksConfig(url, hksSingle, "hks", "test", hksWorkerHosts(4)),
				ConfigPlanChecks: expectInPlaceWithWorkers(hksWorkerHosts(4)),
				Check: resource.ComposeTestCheckFunc(
					appliance.expectWorkers(hksWorkerHosts(4)+",192.0.2.40"),
					// Recorded as planned: the joiner is not in it yet.
					resource.TestCheckResourceAttr(hksResourceName, "config_hks.manual.worker_hosts_all.#", "4"),
				),
			},
			{
				// The next refresh reports the joiner, and plans nothing.
				Config: hksConfig(url, hksSingle, "hks", "test", hksWorkerHosts(4)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.TestCheckResourceAttr(hksResourceName, "config_hks.manual.worker_hosts_all.#", "5"),
			},
		},
	})
}

// A worker joins during the apply and the read after the apply fails too:
// the planned list is recorded, with the warning, and the next refresh reads
// the appliance's workers; nothing stale outlives it.
func TestUnitTerraformHKSWorkerJoinsDuringApplyListUnreadable(t *testing.T) {
	requireTerraform(t)

	appliance := newFakeAppliance(t, hksSingle)
	url := appliance.start()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: hksConfig(url, hksSingle, "hks", "test", hksWorkerHosts(3)),
				Check:  appliance.expectWorkers(hksWorkerHosts(3)),
			},
			{
				PreConfig: func() {
					appliance.joinDuringApply = "192.0.2.40"
					appliance.failWorkerListAfterAdd = true
				},
				Config:           hksConfig(url, hksSingle, "hks", "test", hksWorkerHosts(4)),
				ConfigPlanChecks: expectInPlaceWithWorkers(hksWorkerHosts(4)),
				Check: resource.ComposeTestCheckFunc(
					appliance.expectWorkers(hksWorkerHosts(4)+",192.0.2.40"),
					resource.TestCheckResourceAttr(hksResourceName, "config_hks.manual.worker_hosts_all.#", "4"),
				),
			},
			{
				Config: hksConfig(url, hksSingle, "hks", "test", hksWorkerHosts(4)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.TestCheckResourceAttr(hksResourceName, "config_hks.manual.worker_hosts_all.#", "5"),
			},
		},
	})
}

// A configured worker address respelled (an IPv6 address written another
// way) is the same worker: nothing is added or removed, and worker_hosts_all
// is planned with the new spelling, which is how the read records a
// configured worker.
func TestUnitTerraformHKSWorkerRespelled(t *testing.T) {
	requireTerraform(t)

	appliance := newFakeAppliance(t, hksSingle)
	url := appliance.start()
	const workers = "2001:db8::21,2001:db8::22,2001:db8::23"
	const respelled = "2001:db8::21,2001:DB8:0:0:0:0:0:22,2001:db8::23"
	var added int

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: hksConfig(url, hksSingle, "hks", "test", workers),
				Check:  appliance.expectWorkers(workers),
			},
			{
				PreConfig:        func() { added = len(appliance.added) },
				Config:           hksConfig(url, hksSingle, "hks", "test", respelled),
				ConfigPlanChecks: expectInPlaceWithWorkers(respelled),
				Check: resource.ComposeTestCheckFunc(
					appliance.expectWorkers(workers),
					resource.TestCheckTypeSetElemAttr(hksResourceName, "config_hks.manual.worker_hosts_all.*", "2001:DB8:0:0:0:0:0:22"),
					func(*terraform.State) error {
						if len(appliance.added) != added || len(appliance.removed) != 0 {
							return fmt.Errorf("added %d, removed %d; a respelling adds and removes nothing",
								len(appliance.added)-added, len(appliance.removed))
						}

						return nil
					},
				),
			},
			{
				Config: hksConfig(url, hksSingle, "hks", "test", respelled),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// A worker whose address comes from another resource is not known when the
// plan is made: the plan is an in-place update with worker_hosts_all unknown,
// and the apply adds the worker once the address is known.
func TestUnitTerraformHKSWorkerAddressUnknownAtPlan(t *testing.T) {
	requireTerraform(t)

	appliance := newFakeAppliance(t, hksSingle)
	url := appliance.start()
	withUnknown := `resource "terraform_data" "worker" { input = "192.0.2.24" }` + "\n" +
		strings.Replace(hksConfig(url, hksSingle, "hks", "test", hksWorkerHosts(3)+",terraform_data.worker.output"),
			`"terraform_data.worker.output"`, `terraform_data.worker.output`, 1)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: hksConfig(url, hksSingle, "hks", "test", hksWorkerHosts(3)),
				Check:  appliance.expectWorkers(hksWorkerHosts(3)),
			},
			{
				Config: withUnknown,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(hksResourceName, plancheck.ResourceActionUpdate),
						plancheck.ExpectUnknownValue(hksResourceName,
							tfjsonpath.New("config_hks").AtMapKey("manual").AtMapKey("worker_hosts_all")),
					},
				},
				Check: resource.ComposeTestCheckFunc(
					appliance.expectWorkers(hksWorkerHosts(4)),
					resource.TestCheckResourceAttr(hksResourceName, "config_hks.manual.worker_hosts_all.#", "4"),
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

// A removal does not wait on a running removal that is another current
// worker's, nor on a resize of the cluster that is not a worker removal:
// both are under way throughout, with the status text the appliance gives
// them, and hold nothing, so the removal is issued at once.
func TestUnitTerraformHKSWorkerRemovalIgnoresOtherWorkers(t *testing.T) {
	requireTerraform(t)
	cluster.SetHKSWorkerRemoveHoldForTest(t, time.Hour)

	appliance := newFakeAppliance(t, hksSingle)
	url := appliance.start()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: hksConfig(url, hksSingle, "hks", "test", hksWorkerHosts(4)),
				Check:  appliance.expectWorkers(hksWorkerHosts(4)),
			},
			{
				PreConfig: func() {
					appliance.mu.Lock()
					defer appliance.mu.Unlock()
					appliance.deleteCalls = 0
					other := appliance.drainProcess(720, "hks-worker-2", map[string]any{"status": "draining worker node"})
					delete(other, "endDate")
					appliance.history = append([]map[string]any{
						other,
						{
							"id": 721, "status": "resizing", "displayName": "hks",
							"processType": map[string]any{"code": "resize", "name": "resize"},
							"message":     "Resizing hks",
							"startDate":   time.Now().UTC().Format(time.RFC3339Nano),
						},
					}, appliance.history...)
				},
				Config:           hksConfig(url, hksSingle, "hks", "test", hksWorkerHosts(3)),
				ConfigPlanChecks: expectInPlace(),
				Check: resource.ComposeTestCheckFunc(
					appliance.expectWorkers(hksWorkerHosts(3)),
					func(*terraform.State) error {
						if appliance.deleteCalls != 1 || fmt.Sprint(appliance.removed) != "[192.0.2.24]" {
							return fmt.Errorf("deleteCalls = %d, removed = %v; want the removal issued at once, once",
								appliance.deleteCalls, appliance.removed)
						}

						return nil
					},
				),
			},
		},
	})
}

// A removal the appliance never completes is reported after the attempts
// are used up, saying what was observed.
func TestUnitTerraformHKSWorkerRemovalNeverCompletes(t *testing.T) {
	requireTerraform(t)
	cluster.SetHKSWorkerTimingForTest(t, 50*time.Millisecond, 200*time.Millisecond, 2)

	appliance := newFakeAppliance(t, hksSingle)
	url := appliance.start()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: hksConfig(url, hksSingle, "hks", "test", hksWorkerHosts(4)),
			},
			{
				PreConfig: func() { appliance.drainOnly = 100 },
				Config:    hksConfig(url, hksSingle, "hks", "test", hksWorkerHosts(3)),
				// The report quotes the newest step the history records for the
				// worker: a drain that completed, so it is the removal after it
				// that did not.
				ExpectError: regexp.MustCompile(`(?s)accepted\s+the\s+removal\s+2\s+times.*newest\s+removal\s+step\s+for\s+the\s+worker.*` +
					`drainNode\s+\(status\s+complete\):\s+Draining\s+hks-worker-4`),
			},
		},
	})
}

// A Manual cluster reports ok before any node is installed. Creation must
// wait for the nodes and report the appliance's failure.
func TestUnitTerraformHKSCreateWithoutNodes(t *testing.T) {
	requireTerraform(t)

	appliance := newFakeAppliance(t, hksSingle)
	appliance.createWithoutNodes = true
	url := appliance.start()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{{
			Config:      hksConfig(url, hksSingle, "empty", "test", hksWorkerHosts(hksSingle.workers)),
			ExpectError: regexp.MustCompile(`No kube masters found`),
		}},
	})
}

// A cluster that authenticates with a password creates and adds workers with it.
func TestUnitTerraformHKSPasswordAuth(t *testing.T) {
	requireTerraform(t)

	appliance := newFakeAppliance(t, hksSingle)
	appliance.password = true
	url := appliance.start()

	config := func(workers string) string {
		return strings.ReplaceAll(hksConfig(url, hksSingle, "password", "test", workers),
			`ssh_key_pair_id = 1`, `ssh_password_wo = "secret"`)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{Config: config(hksWorkerHosts(hksSingle.workers))},
			{
				Config: config(hksWorkerHosts(hksSingle.workers + 1)),
				Check: func(*terraform.State) error {
					added := appliance.added[len(appliance.added)-1]
					if added["sshPassword"] != "secret" || added["sshKeyPair"] != nil {
						return fmt.Errorf("a password cluster must add workers with the password: %v", added)
					}

					return nil
				},
			},
		},
	})
}

// Invalid configurations fail at plan time, before any cluster is created.
func TestUnitTerraformHKSValidation(t *testing.T) {
	requireTerraform(t)

	const lbBlock = "\n    load_balancer = {\n      vip_pool_id = 1\n    }"

	for _, tc := range []struct {
		name   string
		layout hksLayoutCase
		old    string
		new    string
		want   string
	}{
		{
			name: "HA layout requires exactly three masters", layout: hksHA,
			old: `"192.0.2.11", "192.0.2.12", "192.0.2.13"`, new: `"192.0.2.11", "192.0.2.12"`,
			want: "Wrong number of master hosts",
		},
		{
			name: "Hybrid HA layout rejects four masters", layout: hksHybridHA,
			old: `"192.0.2.11", "192.0.2.12", "192.0.2.13"`, new: `"192.0.2.11", "192.0.2.12", "192.0.2.13", "192.0.2.14"`,
			want: "Wrong number of master hosts",
		},
		{
			name: "single layout requires exactly one master", layout: hksSingle,
			old: `master_hosts = ["192.0.2.11"]`, new: `master_hosts = ["192.0.2.11", "192.0.2.12"]`,
			want: "Wrong number of master hosts",
		},
		{
			name: "requires a worker", layout: hksHybrid,
			old: `worker_hosts = ["192.0.2.21"]`, new: `worker_hosts = []`,
			want: "Invalid Attribute Value",
		},
		{
			// Morpheus holds a cluster to the layout's worker count.
			name: "needs the layout's workers", layout: hksSingle,
			old: `worker_hosts = ["192.0.2.21", "192.0.2.22", "192.0.2.23"]`, new: `worker_hosts = ["192.0.2.21", "192.0.2.22"]`,
			want: `requires at least 3\s+worker host`,
		},
		{
			name: "roles must not overlap", layout: hksHybrid,
			old: `worker_hosts = ["192.0.2.21"]`, new: `worker_hosts = ["192.0.2.11"]`,
			want: "Duplicate host address",
		},
		{
			name: "individual IPs required", layout: hksHybrid,
			old: `worker_hosts = ["192.0.2.21"]`, new: `worker_hosts = ["192.0.2.21,192.0.2.22"]`,
			want: "Invalid network address",
		},
		{
			name: "Hybrid HA layout requires a load balancer", layout: hksHybridHA,
			old: lbBlock, new: "",
			want: "Missing API load balancer",
		},
		{
			name: "HA layout takes no load balancer", layout: hksHA,
			old: "config_hks = {", new: "config_hks = {" + lbBlock,
			want: "takes no API load balancer",
		},
		{
			// The pool decides the address: the two are alternatives.
			name: "load balancer takes an address or a pool, not both", layout: hksHybridHA,
			old: lbBlock, new: "\n    load_balancer = {\n      vip_address = \"192.0.2.10\"\n      vip_pool_id = 1\n    }",
			want: `2 attributes specified when one \(and only one\)`,
		},
		{
			name: "load balancer needs an address or a pool", layout: hksHybridHA,
			old: lbBlock, new: "\n    load_balancer = {\n      type_id = \"-4\"\n    }",
			want: `No attribute specified when one \(and only one\)`,
		},
		{
			name: "load balancer type is a built-in one", layout: hksHybridHA,
			old: lbBlock, new: "\n    load_balancer = {\n      type_id = \"5\"\n      vip_pool_id = 1\n    }",
			want: "value must be one of",
		},
		{
			name: "single layout has no image server", layout: hksSingle,
			old: "config_hks = {", new: "config_hks = {\n    image_server_enabled = true",
			want: "does not support an image server",
		},
		{
			name: "SSH authentication required", layout: hksSingle,
			old: `ssh_key_pair_id = 1`, new: ``,
			want: "Missing SSH authentication",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Only the layout lookup is allowed.
			appliance := newFakeAppliance(t, tc.layout)
			appliance.readOnly = true
			url := appliance.start()

			config := hksConfig(url, tc.layout, "invalid", "test", hksWorkerHosts(tc.layout.workers))
			if !strings.Contains(config, tc.old) {
				t.Fatalf("test configuration does not contain %q", tc.old)
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
				Steps: []resource.TestStep{{
					Config:      strings.Replace(config, tc.old, tc.new, 1),
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})
		})
	}
}

// An existing HVM cluster keeps its payload, update, and delete behaviour.
func TestUnitTerraformExistingHvmLifecycle(t *testing.T) {
	requireTerraform(t)

	appliance := newFakeAppliance(t, hksSingle)
	appliance.hvm = true
	url := appliance.start()

	config := fmt.Sprintf(`
provider "hpe" {
  morpheus {
    url          = %q
    access_token = "test-token"
  }
}

resource "hpe_morpheus_cluster" "existing_hvm" {
  name      = "existing-hvm"
  cloud_id  = 1
  group_id  = 1
  layout_id = 100
  config_hvm = {
    cpu_arch          = "x86_64"
    cpu_model         = "host-model"
    power_policy      = "balanced"
    dynamic_placement = false
  }
  server = {
    service_plan_id = 1
    ssh_hosts       = [{ name = "host1", ip = "192.0.2.11" }]
    ssh_username    = "ubuntu"
    ssh_key_pair_id = 1
    lvm_enabled     = false
  }
}
`, url)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.TestCheckResourceAttr("hpe_morpheus_cluster.existing_hvm",
					"cluster_type_code", "mvm-cluster"),
			},
			{
				Config: strings.ReplaceAll(config, `name      = "existing-hvm"`, `name      = "renamed-hvm"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("hpe_morpheus_cluster.existing_hvm", plancheck.ResourceActionUpdate),
					},
				},
			},
		},
	})
}

// State written before config_hks existed stays readable, without HKS settings.
func TestUnitClusterAcceptsStateWithoutHKSAttributes(t *testing.T) {
	ctx := context.Background()
	factories := testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil)

	server, err := factories["hpe"]()
	if err != nil {
		t.Fatal(err)
	}

	resp, err := server.UpgradeResourceState(ctx, &tfprotov6.UpgradeResourceStateRequest{
		TypeName: "hpe_morpheus_cluster",
		Version:  0,
		RawState: &tfprotov6.RawState{JSON: []byte(`{
		  "id":42,"name":"existing-hvm","cloud_id":1,"group_id":1,"layout_id":100,
		  "config_hvm":{"cpu_arch":"x86_64","cpu_model":"host-model","power_policy":"balanced"},
		  "server":{"lvm_enabled":false,"ssh_hosts":[{"ip":"192.0.2.11","name":"host1"}]}
		}`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, diagnostic := range resp.Diagnostics {
		if diagnostic.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("old state must remain readable: %s: %s", diagnostic.Summary, diagnostic.Detail)
		}
	}

	schemas, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	value, err := resp.UpgradedState.Unmarshal(schemas.ResourceSchemas["hpe_morpheus_cluster"].ValueType())
	if err != nil {
		t.Fatal(err)
	}

	var attributes, servers map[string]tftypes.Value
	if err := value.As(&attributes); err != nil {
		t.Fatal(err)
	}
	if !attributes["config_hks"].IsNull() {
		t.Fatal("an existing HVM cluster must not acquire HKS configuration")
	}
	if err := attributes["server"].As(&servers); err != nil {
		t.Fatal(err)
	}
	if servers["ssh_hosts"].IsNull() || servers["lvm_enabled"].IsNull() {
		t.Fatal("existing server settings were lost")
	}
	if !servers["software_raid_enabled"].IsNull() {
		t.Error("the new software_raid_enabled must be null for older state")
	}
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func requireTerraform(t *testing.T) {
	t.Helper()

	if os.Getenv("TF_ACC_TERRAFORM_PATH") == "" {
		if _, err := exec.LookPath("terraform"); err != nil {
			t.Skip("Terraform CLI is not installed; set TF_ACC_TERRAFORM_PATH to run this test")
		}
	}
}

func expectInPlace() resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(hksResourceName, plancheck.ResourceActionUpdate)},
	}
}

// expectInPlaceWithWorkers is expectInPlace with the plan's worker_hosts_all
// known and equal to the given workers (comma-separated), and the read-only
// cpu_placement_mode left as recorded rather than "known after apply": what
// an operator reads as the whole membership being replaced.
func expectInPlaceWithWorkers(workers string) resource.ConfigPlanChecks {
	expected := make([]knownvalue.Check, 0)
	for _, worker := range strings.Split(workers, ",") {
		expected = append(expected, knownvalue.StringExact(worker))
	}

	return resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{
			plancheck.ExpectResourceAction(hksResourceName, plancheck.ResourceActionUpdate),
			plancheck.ExpectKnownValue(hksResourceName,
				tfjsonpath.New("config_hks").AtMapKey("manual").AtMapKey("worker_hosts_all"), knownvalue.SetExact(expected)),
			plancheck.ExpectKnownValue(hksResourceName, tfjsonpath.New("cpu_placement_mode"), knownvalue.Null()),
		},
	}
}

// hksConfig renders an HKS cluster for the layout, with the given workers
// (comma-separated). An empty description is left out of the configuration.
func hksConfig(url string, layout hksLayoutCase, name, description, workers string) string {
	masters := `"192.0.2.11"`
	if layout.masters == 3 {
		masters += `, "192.0.2.12", "192.0.2.13"`
	}

	lb := ""
	if layout.lb {
		lb = "\n    load_balancer = {\n      vip_pool_id = 1\n    }"
	}

	imageServer := ""
	if layout.imageServer {
		imageServer = "\n    image_server_enabled = true"
	}

	descriptionLine := ""
	if description != "" {
		descriptionLine = fmt.Sprintf("\n  description = %q", description)
	}

	return fmt.Sprintf(`
provider "hpe" {
  morpheus {
    url          = %q
    access_token = "test-token"
  }
}

resource "hpe_morpheus_cluster" "test" {
  name        = %q%s
  cloud_id    = 1
  group_id    = 1
  layout_id   = %d
  config_hks = {%s%s
    manual = {
      master_hosts = [%s]
      worker_hosts = [%s]
    }
  }
  server = {
    service_plan_id = 1
    ssh_username    = "ubuntu"
    ssh_key_pair_id = 1
  }
}
`, url, name, descriptionLine, layout.id, imageServer, lb, masters, hostList(workers))
}

// hostList renders comma-separated addresses as an HCL list body.
func hostList(hosts string) string {
	quoted := make([]string, 0)
	for _, host := range strings.Split(hosts, ",") {
		quoted = append(quoted, fmt.Sprintf("%q", host))
	}

	return strings.Join(quoted, ", ")
}

// fakeAppliance is the subset of the Morpheus API the cluster resource uses.
type fakeAppliance struct {
	t      *testing.T
	layout hksLayoutCase

	// Behaviour switches.
	hvm                bool
	password           bool
	readOnly           bool // fail on any write: the plan must be rejected first
	createWithoutNodes bool
	failHost           string
	// postProvisionFailHost is a host whose add fails after provisioning,
	// in Morpheus's post-provision steps: the host keeps the status
	// provisioned, the cluster history records the failure, and no SDN
	// onboarding is ever started for it.
	postProvisionFailHost string
	// postProvisionPolls is how many history reads a host's post-provision
	// process stays running before it completes (or fails).
	postProvisionPolls int
	historyReads       int

	mu                sync.Mutex
	cluster           map[string]any
	hvmServerSettings map[string]any
	workers           []map[string]any
	// drainOnly is how many worker removals the appliance accepts and
	// drains without removing the worker, as Morpheus does when it has no
	// node name recorded for the server yet; deleteCalls counts them all.
	drainOnly int
	// workerListFailures is how many worker list requests fail next.
	workerListFailures int
	// failWorkerListAfterReady arms one worker list failure once a list has
	// been served in which every worker is ready. The create wait and the
	// add-worker wait stop at such a list, so the failure lands on the read
	// that follows the apply.
	failWorkerListAfterReady bool
	// failWorkerListAfterAdd makes the next add-worker call set
	// failWorkerListAfterReady, for the read after an in-place change.
	failWorkerListAfterAdd bool
	// unmanagedWorkerAtCreate is a worker the cluster has from its creation
	// that Terraform does not manage, so the appliance's list differs from
	// the configured one and a recorded value tells which was used.
	unmanagedWorkerAtCreate string
	// workerListOutcomes records every worker list request: "ok" or "fail".
	workerListOutcomes []string
	deleteCalls        int
	nextServerID       int
	// vmsOnHost names the virtual machines running on an HVM host, by the
	// host's address; a host with any is refused removal unless it is
	// evacuated: maintenance mode moves them off after maintenancePolls
	// reads of the host's guests (never when maintenanceStalls), or is
	// refused with maintenanceRefusal as Morpheus refuses it for a pinned
	// guest. maintenanceCalls counts the requests.
	vmsOnHost        map[string][]string
	maintenancePolls int
	// joinDuringApply, when set, is a worker that appears in the cluster on
	// the next add: one added outside Terraform while the apply runs, after
	// the plan was made.
	joinDuringApply string
	// drainReads makes a worker removal run as the appliance runs it: the
	// DELETE only queues a job whose drain shows as a running drainNode
	// process in the history for drainReads history reads (the provider
	// reads the history once per retry window, so this counts retry windows,
	// not time); the worker leaves the list one read before the process
	// completes. stuckRemoval serves a drainNode process that never
	// completes and never removes the worker.
	drainReads   int
	stuckRemoval bool
	// pendingRemovalID is the worker a queued removal job will remove once
	// pendingRemovalAfter history reads have passed.
	pendingRemovalID    string
	pendingRemovalAfter int
	// maintenanceStalls keeps the job running without moving a guest;
	// maintenanceNeverStarts leaves the request queued, the host untouched.
	maintenanceStalls      bool
	maintenanceNeverStarts bool
	maintenanceRefusal     string
	// maintenanceGivesUp makes Morpheus end maintenance mode after
	// maintenancePolls reads without moving the guests, as it does when its
	// background work fails: maintenance mode off, status provisioned, and
	// this as the status message.
	maintenanceGivesUp string
	maintenanceCalls   int
	maintenanceReads   map[string]int
	// deleteAwaitsApproval makes host removals answer as a delete-approval
	// policy does: success, "Pending Delete Approval", host kept.
	deleteAwaitsApproval bool
	// hvmLayoutVersion, when set, is served as the HVM layout's clusterVersion
	// instead of the fixture's 2.0.
	hvmLayoutVersion string
	// sdn makes the HVM cluster SDN-enabled, with network server 7 as its
	// controller. The hosts created with the cluster are registered with it.
	// A host added later is registered once its record has been read
	// sdnOnboardReads times, as the SDN plugin finishes onboarding it in the
	// background; never when sdnOnboardFails. With sdnPreflightAlarm the
	// plugin instead raises its pre-flight alarm for the host.
	sdn               bool
	sdnOnboardReads   int
	sdnOnboardFails   bool
	sdnPreflightAlarm bool
	sdnReads          map[string]int
	sdnRegistered     map[string]bool
	alarms            []map[string]any
	alarmQueries      int
	// history is what GET /api/clusters/42/history answers: a failed
	// "server provision" process is recorded for a node that fails to add.
	history []map[string]any
	added   []map[string]any
	addedAt []time.Time // when each add arrived
	// removedAt is when the last host deletion arrived; droppedAt when a
	// worker was last dropped out of band, and listedAfterDrop when the
	// inventory was first read after that (the refresh that notices it).
	removedAt, droppedAt, listedAfterDrop time.Time
	removed                               []string
	clusterReads                          int
}

func newFakeAppliance(t *testing.T, layout hksLayoutCase) *fakeAppliance {
	t.Helper()

	return &fakeAppliance{t: t, layout: layout}
}

// start serves the appliance until the test ends and returns its URL.
func (f *fakeAppliance) start() string {
	srv := httptest.NewServer(http.HandlerFunc(f.serveHTTP))
	f.t.Cleanup(srv.Close)

	return srv.URL
}

func (f *fakeAppliance) serveHTTP(w http.ResponseWriter, req *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")

	switch {
	case req.URL.Path == "/api/whoami" && req.Method == http.MethodGet:
		_, _ = w.Write([]byte(`{"isMasterAccount":true,"user":{"roles":[{"authority":"System Admin"}]},
		"permissions":[{"code":"admin-accounts","access":"full"},{"code":"admin-servers","access":"full"},
		{"code":"ComputeSite","access":"full"},{"code":"ComputeZone","access":"full"}]}`))
	case req.URL.Path == "/api/servers" && req.Method == http.MethodGet:
		if !f.droppedAt.IsZero() && f.listedAfterDrop.IsZero() {
			f.listedAfterDrop = time.Now()
		}
		f.serveHostList(w, req)
	case strings.HasPrefix(req.URL.Path, "/api/servers/") && f.hvm &&
		(req.Method == http.MethodDelete || req.Method == http.MethodPut):
		f.serveHost(w, req)
	case strings.HasPrefix(req.URL.Path, "/api/servers/") && req.Method == http.MethodGet:
		if f.hvm {
			for _, host := range f.workers {
				if fmt.Sprint(host["id"]) == strings.TrimPrefix(req.URL.Path, "/api/servers/") {
					server := map[string]any{}
					for key, value := range f.hvmServerSettings {
						server[key] = value
					}
					for key, value := range host {
						if !strings.HasPrefix(key, "_") {
							server[key] = value
						}
					}
					f.stampSDN(server)
					_ = json.NewEncoder(w).Encode(map[string]any{"server": server})

					return
				}
			}
			w.WriteHeader(http.StatusNotFound)

			return
		}
		// No SSH password hash is exposed by this fake appliance.
		_, _ = w.Write([]byte(`{"server":{}}`))
	case req.URL.Path == "/api/health/alarms" && req.Method == http.MethodGet:
		f.alarmQueries++
		_ = json.NewEncoder(w).Encode(map[string]any{"alarms": f.alarms, "meta": map[string]any{"total": len(f.alarms)}})
	case req.URL.Path == "/api/service-plans/1" && req.Method == http.MethodGet:
		_, _ = w.Write([]byte(`{"servicePlan":{"id":1,"provisionType":{"code":"manual"}}}`))
	case strings.HasPrefix(req.URL.Path, "/api/library/cluster-layouts/") && req.Method == http.MethodGet:
		f.serveLayout(w)
	case req.URL.Path == "/api/clusters/42/history" && req.Method == http.MethodGet:
		f.serveHistory(w)
	case req.URL.Path == "/api/clusters/42/host-profile" && req.Method == http.MethodGet:
		// No host profile is attached: the appliance answers 404, which the
		// resource reads as host_profile_id null.
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"success":false,"msg":"Host profile not found"}`))
	case req.URL.Path == "/api/clusters/42/workers" || strings.HasPrefix(req.URL.Path, "/api/clusters/42/servers"):
		if f.readOnly {
			f.t.Errorf("unexpected worker request for an invalid configuration: %s %s", req.Method, req.URL.Path)
			w.WriteHeader(http.StatusBadRequest)

			return
		}
		f.serveWorkers(w, req)
	case req.URL.Path == "/api/clusters" || req.URL.Path == "/api/clusters/42":
		if f.readOnly {
			f.t.Errorf("unexpected cluster request for an invalid configuration: %s %s", req.Method, req.URL.Path)
			w.WriteHeader(http.StatusBadRequest)

			return
		}
		f.serveCluster(w, req)
	default:
		f.t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeAppliance) serveLayout(w http.ResponseWriter) {
	fixture := "hks_layout_" + f.layout.kind + ".json"
	if f.hvm {
		fixture = "hvm_layout_2.json"
	}
	data, err := os.ReadFile(filepath.Join("testdata", fixture))
	if err != nil {
		f.t.Errorf("read layout fixture: %v", err)
		w.WriteHeader(http.StatusInternalServerError)

		return
	}
	if f.hvm && f.hvmLayoutVersion != "" {
		// An HVM layout of another version, for instance 1.3, whose hosts
		// are not managed in place.
		var body map[string]any
		if err := json.Unmarshal(data, &body); err != nil {
			f.t.Errorf("decode layout fixture: %v", err)
		}
		layout, _ := body["layout"].(map[string]any)
		layout["clusterVersion"] = f.hvmLayoutVersion
		data, _ = json.Marshal(body)
	}

	_, _ = w.Write(data)
}

func (f *fakeAppliance) serveCluster(w http.ResponseWriter, req *http.Request) {
	switch req.Method {
	case http.MethodPost:
		body, ok := f.decodeCluster(w, req)
		if !ok {
			return
		}
		f.createCluster(body)
		f.writeCluster(w, body)
	case http.MethodPut:
		body, ok := f.decodeCluster(w, req)
		if !ok {
			return
		}
		if !f.hvm {
			for key := range body {
				if key != "name" && key != "description" {
					f.t.Errorf("an HKS update must only send name and description: %v", body)
				}
			}
		}
		f.writeCluster(w, body)
	case http.MethodGet:
		if f.cluster == nil {
			w.WriteHeader(http.StatusNotFound)

			return
		}
		if f.createWithoutNodes {
			f.clusterReads++
			f.cluster["servers"] = []map[string]any{}
			f.cluster["provisionComplete"] = false
			f.workers = nil
			if f.clusterReads > 1 {
				f.cluster["status"] = "error"
				f.cluster["statusMessage"] = "No kube masters found"
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"cluster": f.cluster})
	case http.MethodDelete:
		query := req.URL.Query()
		if !f.hvm && (query.Get("removeResources") != "off" || query.Get("removeInstances") != "off") {
			f.t.Error("an HKS delete must keep the existing machines")
		}
		if f.hvm && (query.Has("removeResources") || query.Has("removeInstances")) {
			f.t.Error("an HVM delete must keep its existing query flags")
		}
		f.cluster = nil
		f.workers = nil
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
	default:
		f.t.Errorf("unexpected method %s", req.Method)
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (f *fakeAppliance) decodeCluster(w http.ResponseWriter, req *http.Request) (map[string]any, bool) {
	var body struct {
		Cluster map[string]any `json:"cluster"`
	}
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		f.t.Errorf("decode payload: %v", err)
		w.WriteHeader(http.StatusBadRequest)

		return nil, false
	}

	return body.Cluster, true
}

// createCluster records a new cluster and checks the payload against the layout.
func (f *fakeAppliance) createCluster(body map[string]any) {
	server, _ := body["server"].(map[string]any)
	config, _ := server["config"].(map[string]any)

	if !f.hvm {
		if _, hasLB := body["lbInstances"]; hasLB != f.layout.lb {
			f.t.Errorf("layout %s: lbInstances sent = %t, want %t", f.layout.kind, hasLB, f.layout.lb)
		}
		if _, hasImageServer := config["imageServer"]; hasImageServer != f.layout.imageServer {
			f.t.Errorf("layout %s: imageServer sent = %t, want %t", f.layout.kind, hasImageServer, f.layout.imageServer)
		}
		if body["type"] != "kubernetes-cluster" {
			f.t.Errorf("cluster type = %v, want kubernetes-cluster", body["type"])
		}
	}
	if f.password && (server["sshPassword"] != "secret" || server["sshKeyPair"] != nil) {
		f.t.Errorf("password authentication must send sshPassword without a key pair: %v", server)
	}

	f.cluster = map[string]any{
		"id": 42, "status": "ok", "serviceUrl": "https://192.0.2.10:6443",
		"config": config, "zone": map[string]any{"id": 1}, "site": map[string]any{"id": 1},
		"layout": body["layout"], "type": map[string]any{"id": 1, "name": "Kubernetes Cluster"},
	}

	if f.hvm {
		f.cluster["type"] = map[string]any{"id": 2, "name": "HVM"}
		f.hvmServerSettings = map[string]any{}
		f.hvmServerSettings["config"] = config
		f.hvmServerSettings["interfaces"] = []map[string]any{{"name": "eth0"}}
		for _, key := range []string{"plan", "sshUsername", "sshPort", "sshKeyPair", "dataDevice", "softwareRaid", "visibility"} {
			if value, ok := server[key]; ok {
				f.hvmServerSettings[key] = value
			}
		}
		if value, ok := server["lvmEnabled"]; ok {
			f.hvmServerSettings["lvmEnabled"] = value == "on"
		}
		if f.sdn {
			// The SDN plugin records the association on the cluster, not on
			// the hosts' shared configuration.
			clusterConfig := map[string]any{"cn2Status": "enabled", "cn2NetworkServerId": "7"}
			for key, value := range config {
				clusterConfig[key] = value
			}
			f.cluster["config"] = clusterConfig
		}
		// The existing machines become the cluster's hosts.
		if hosts, ok := server["sshHosts"].([]any); ok {
			for _, item := range hosts {
				host, _ := item.(map[string]any)
				f.addWorker(fmt.Sprint(host["name"]), fmt.Sprint(host["ip"]), "provisioned")
				f.registerSDN(f.workers[len(f.workers)-1])
			}
		}
		// lvmEnabled is the "on"/"off" string the API reads, for every cluster type.
		if lvm, isString := server["lvmEnabled"].(string); !isString || (lvm != "on" && lvm != "off") {
			f.t.Errorf("HVM lvmEnabled = %v, want \"on\" or \"off\"", server["lvmEnabled"])
		}

		return
	}

	// Morpheus names creation-time workers <cluster>-worker-N.
	f.workers = nil
	if hosts, ok := server["sshWorkerHosts"].(string); ok {
		for i, host := range strings.Split(hosts, ",") {
			f.addWorker(fmt.Sprintf("%v-worker-%d", body["name"], i+1), host, "provisioned")
		}
	}
	if f.unmanagedWorkerAtCreate != "" {
		f.addWorker("manual-"+f.unmanagedWorkerAtCreate, f.unmanagedWorkerAtCreate, "provisioned")
	}
	if hosts, ok := server["sshMasterHosts"].(string); ok {
		servers := make([]map[string]any, 0)
		for i := range strings.Split(hosts, ",") {
			servers = append(servers, map[string]any{"id": 200 + i})
		}
		f.cluster["servers"] = append(servers, f.workers...)
		f.cluster["provisionComplete"] = true
	}
}

func (f *fakeAppliance) writeCluster(w http.ResponseWriter, body map[string]any) {
	f.cluster["name"] = body["name"]
	f.cluster["description"] = body["description"]
	if f.cluster["description"] == "" {
		f.cluster["description"] = nil
	}

	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "cluster": f.cluster})
}

// allWorkersReady reports whether every worker is provisioned, which is
// where the create wait and the add-worker wait stop.
func (f *fakeAppliance) allWorkersReady() bool {
	for _, worker := range f.workers {
		if worker["status"] != "provisioned" {
			return false
		}
	}

	return len(f.workers) > 0
}

func (f *fakeAppliance) addWorker(name, host, status string) {
	f.nextServerID++
	f.workers = append(f.workers, map[string]any{
		"id": 100 + f.nextServerID, "name": name, "hostname": name, "sshHost": host,
		"internalIp": host, "externalIp": host, "status": status,
	})
	if status == "failed" {
		// What the appliance records: the install script's output on the
		// failed step of the node's "server provision" process.
		f.history = append([]map[string]any{{
			"id": 500 + f.nextServerID, "status": "failed", "displayName": name,
			"processType": map[string]any{"name": "server provision"}, "startDate": time.Now().UTC().Format(time.RFC3339),
			"message": "E: Unable to satisfy dependencies",
			"events": []map[string]any{{
				"status": "failed", "processType": map[string]any{"name": "execute script"},
				"error": "E: Unable to satisfy dependencies: ceph-common 20.2.0-0ubuntu2 is held",
			}},
		}}, f.history...)
	}
	if f.hvm && host != "" && status != "failed" {
		// Morpheus runs the host's post-provision steps once it is provisioned,
		// as a process of its own in the cluster's history, with the server's
		// id; the host keeps the status provisioned throughout. The process
		// completes after postProvisionPolls history reads -- or fails, for
		// postProvisionFailHost: the cluster goes failed, the entry says why.
		process := map[string]any{
			"id": 600 + f.nextServerID, "status": "complete", "displayName": name, "serverId": 100 + f.nextServerID,
			"processType": map[string]any{"code": "postProvisionServer", "name": "Post-Provision"},
			"startDate":   time.Now().UTC().Format(time.RFC3339Nano),
			"_readyAfter": f.historyReads + f.postProvisionPolls,
		}
		if host == f.postProvisionFailHost {
			process["status"] = "failed"
			process["message"] = "base64: /tmp/.corosync_authkey_b64: No such file or directory"
			if f.cluster != nil {
				f.cluster["status"] = "failed"
			}
			if f.sdn {
				f.sdnOnboardFails = true
			}
		}
		f.history = append([]map[string]any{process}, f.history...)
	}
}

// startWorkerRemovalLocked queues the removal job for the worker at the host:
// a drainNode process that runs for drainReads history reads, the worker
// leaving the list one read before it completes. The caller holds f.mu.
func (f *fakeAppliance) startWorkerRemovalLocked(host string) {
	f.pendingRemovalID, f.pendingRemovalAfter = host, f.historyReads+f.drainReads
	f.history = append([]map[string]any{f.drainProcess(710, f.hostnameOf(host), map[string]any{
		"_readyAfter": f.historyReads + f.drainReads + 1,
	})}, f.history...)
}

// hostnameOf is the hostname of the worker at the address.
func (f *fakeAppliance) hostnameOf(host string) string {
	for _, worker := range f.workers {
		if worker["sshHost"] == host {
			return fmt.Sprint(worker["hostname"])
		}
	}

	return host
}

// drainProcess is a drainNode process as the appliance records one: the
// cluster's name as its display name, the node it drains in its message.
func (f *fakeAppliance) drainProcess(id int, hostname string, extra map[string]any) map[string]any {
	process := map[string]any{
		"id": id, "status": "complete", "displayName": "hks",
		"processType": map[string]any{"code": "drainNode", "name": "drain node"},
		"message":     "Draining " + hostname,
		"startDate":   time.Now().UTC().Format(time.RFC3339Nano),
		"endDate":     time.Now().UTC().Format(time.RFC3339Nano),
	}
	for key, value := range extra {
		process[key] = value
	}

	return process
}

// startWorkerRemoval is startWorkerRemovalLocked for a test's PreConfig: a
// removal already running when the apply starts.
func (f *fakeAppliance) startWorkerRemoval(host string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.startWorkerRemovalLocked(host)
}

// serveHistory answers GET /api/clusters/42/history: a post-provision
// process is served as running until its read count has passed.
func (f *fakeAppliance) serveHistory(w http.ResponseWriter) {
	f.historyReads++
	if f.pendingRemovalID != "" && f.historyReads > f.pendingRemovalAfter {
		for i, worker := range f.workers {
			if worker["sshHost"] == f.pendingRemovalID {
				f.removed = append(f.removed, fmt.Sprint(worker["sshHost"]))
				f.removedAt = time.Now()
				f.workers = append(f.workers[:i], f.workers[i+1:]...)

				break
			}
		}
		f.pendingRemovalID = ""
	}
	processes := make([]map[string]any, 0, len(f.history))
	for _, entry := range f.history {
		process := map[string]any{}
		for key, value := range entry {
			if key != "_readyAfter" {
				process[key] = value
			}
		}
		if readyAfter, ok := entry["_readyAfter"].(int); ok && f.historyReads <= readyAfter {
			// Under way, as the appliance records it: the status its caller
			// gave the process, and no end date.
			process["status"] = "draining worker node"
			delete(process, "endDate")
		}
		processes = append(processes, process)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"processes": processes})
}

// serveWorkers implements the cluster worker endpoints the CLI uses: list,
// add (POST .../servers), and remove (DELETE .../servers/{id}).
func (f *fakeAppliance) serveWorkers(w http.ResponseWriter, req *http.Request) {
	switch {
	case req.Method == http.MethodGet && req.URL.Path == "/api/clusters/42/workers":
		if f.workerListFailures > 0 {
			f.workerListFailures--
			f.workerListOutcomes = append(f.workerListOutcomes, "fail")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"success":false,"msg":"workers unavailable"}`))

			return
		}
		f.workerListOutcomes = append(f.workerListOutcomes, "ok")
		if f.failWorkerListAfterReady && f.allWorkersReady() {
			f.failWorkerListAfterReady = false
			f.workerListFailures = 1
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"workers": f.workers})
	case req.Method == http.MethodPost && req.URL.Path == "/api/clusters/42/servers":
		var body struct {
			Server map[string]any `json:"server"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			f.t.Errorf("decode worker payload: %v", err)
			w.WriteHeader(http.StatusBadRequest)

			return
		}
		f.added = append(f.added, body.Server)
		f.addedAt = append(f.addedAt, time.Now())

		host, _ := body.Server["sshHost"].(string)
		status := "provisioned"
		if host == f.failHost {
			status = "failed"
		}
		f.addWorker(fmt.Sprint(body.Server["name"]), host, status)
		if f.joinDuringApply != "" {
			// Someone adds a worker in Morpheus while the apply runs.
			f.addWorker("joiner", f.joinDuringApply, "provisioned")
			f.joinDuringApply = ""
		}
		if f.failWorkerListAfterAdd {
			f.failWorkerListAfterAdd = false
			f.failWorkerListAfterReady = true
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
	case req.Method == http.MethodDelete && strings.HasPrefix(req.URL.Path, "/api/clusters/42/servers/"):
		if len(req.URL.Query()) != 0 {
			f.t.Errorf("worker removal must use the cluster endpoint without flags: %s", req.URL)
		}
		id := strings.TrimPrefix(req.URL.Path, "/api/clusters/42/servers/")
		f.deleteCalls++
		for i, worker := range f.workers {
			if fmt.Sprint(worker["id"]) == id {
				switch {
				case f.stuckRemoval:
					// The job's drain runs and never finishes; the appliance
					// records what kubectl printed so far.
					f.history = append([]map[string]any{{
						"id": 700 + f.deleteCalls, "status": "running", "displayName": worker["name"],
						"processType": map[string]any{"code": "drainNode", "name": "drain node"},
						"startDate":   time.Now().UTC().Format(time.RFC3339Nano),
						"message":     "Warning: ignoring DaemonSet-managed Pods: kube-system/kube-proxy-8ncjj",
					}}, f.history...)
				case f.drainReads > 0:
					// Queued: the job drains for drainReads history reads; the
					// worker leaves the list one read before the process
					// completes, as on the appliance (the record is deleted
					// inside the still-running job).
					f.startWorkerRemovalLocked(fmt.Sprint(worker["sshHost"]))
				case f.drainOnly > 0:
					// Drained, cordoned, still in the cluster: the job ran and
					// completed without removing the worker (its node name was
					// not yet recorded).
					f.drainOnly--
					f.history = append([]map[string]any{f.drainProcess(700+f.deleteCalls, fmt.Sprint(worker["hostname"]), nil)},
						f.history...)
				default:
					f.removed = append(f.removed, fmt.Sprint(worker["sshHost"]))
					f.removedAt = time.Now()
					f.workers = append(f.workers[:i], f.workers[i+1:]...)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true})

				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	default:
		f.t.Errorf("unexpected worker request %s %s", req.Method, req.URL.Path)
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// serveHostList answers GET /api/servers: the cluster's hosts for
// clusterId=42, the virtual machines of a host for parentServerId=<id>.
func (f *fakeAppliance) serveHostList(w http.ResponseWriter, req *http.Request) {
	query := req.URL.Query()
	servers := []map[string]any{}

	switch {
	case query.Get("clusterId") == "42":
		for _, worker := range f.workers {
			server := map[string]any{
				"computeServerType": map[string]any{"id": 18, "code": "mvmHost"},
				"serverGroup":       map[string]any{"id": 42},
			}
			for k, v := range worker {
				if !strings.HasPrefix(k, "_") {
					server[k] = v
				}
			}
			servers = append(servers, server)
		}
	case query.Get("parentServerId") != "":
		for _, worker := range f.workers {
			if fmt.Sprint(worker["id"]) != query.Get("parentServerId") {
				continue
			}
			host := fmt.Sprint(worker["sshHost"])
			if worker["_maintenanceQueued"] == true && f.maintenanceNeverStarts {
				// Queued and never picked up.
				worker["_maintenanceQueued"] = "waiting"
			}
			if worker["_maintenanceQueued"] == true && f.maintenanceStalls {
				// The job runs but never gets anywhere: the host stays maintenancing.
				worker["status"] = "maintenancing"
			}
			if worker["_maintenanceQueued"] == true && !f.maintenanceStalls {
				// The queued job: on its first read it starts (status
				// maintenancing); after maintenancePolls reads the guests are
				// gone; a read later Morpheus records status maintenance with
				// the flag -- or the job fails, and the host is provisioned
				// again with the flag off and the failure as its status message.
				if f.maintenanceReads == nil {
					f.maintenanceReads = map[string]int{}
				}
				f.maintenanceReads[host]++
				switch {
				case f.maintenanceGivesUp != "" && f.maintenanceReads[host] > f.maintenancePolls:
					worker["maintenanceMode"] = false
					worker["status"] = "provisioned"
					worker["statusMessage"] = f.maintenanceGivesUp
					delete(worker, "_maintenanceQueued")
				case f.maintenanceReads[host] > f.maintenancePolls+1:
					worker["status"] = "maintenance"
					worker["maintenanceMode"] = true
				case f.maintenanceReads[host] > f.maintenancePolls:
					delete(f.vmsOnHost, host)
				default:
					worker["status"] = "maintenancing"
				}
			}
			for i, name := range f.vmsOnHost[host] {
				servers = append(servers, map[string]any{
					"id": 1000 + i, "name": name, "parentServer": map[string]any{"id": worker["id"], "name": worker["name"]},
				})
			}
		}
	default:
		f.t.Errorf("unexpected host list query: %s", req.URL.RawQuery)
	}

	_ = json.NewEncoder(w).Encode(map[string]any{"servers": servers, "meta": map[string]any{"total": len(servers)}})
}

// serveHost answers DELETE and PUT /api/servers/{id} for an HVM host, and
// PUT /api/servers/{id}/maintenance.
func (f *fakeAppliance) serveHost(w http.ResponseWriter, req *http.Request) {
	id := strings.TrimPrefix(req.URL.Path, "/api/servers/")
	maintenance := strings.HasSuffix(id, "/maintenance")
	id = strings.TrimSuffix(id, "/maintenance")
	for i, worker := range f.workers {
		if fmt.Sprint(worker["id"]) != id {
			continue
		}
		if maintenance {
			f.maintenanceCalls++
			var body struct {
				Server map[string]any `json:"server"`
			}
			if req.Method != http.MethodPut || json.NewDecoder(req.Body).Decode(&body) != nil || body.Server["movePoweredOff"] != true {
				f.t.Errorf("maintenance mode must be entered with PUT and movePoweredOff: %s %s", req.Method, req.URL)
				w.WriteHeader(http.StatusBadRequest)

				return
			}
			if f.maintenanceRefusal != "" {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "msg": f.maintenanceRefusal})

				return
			}
			if worker["status"] == "maintenancing" {
				f.t.Errorf("a maintenance request was queued for a host whose maintenance job is still running")
			}
			// Queued: nothing on the host changes until the job runs.
			worker["_maintenanceQueued"] = true
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true})

			return
		}
		switch req.Method {
		case http.MethodDelete:
			if req.URL.Query().Get("removeResources") != "false" || req.URL.Query().Get("removeInstances") != "false" ||
				req.URL.Query().Get("preserveVolumes") != "true" || req.URL.Query().Has("force") {
				f.t.Errorf("host removal must explicitly preserve resources without forcing: %s", req.URL)
			}
			f.deleteCalls++
			if f.deleteAwaitsApproval {
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "msg": "Pending Delete Approval"})

				return
			}
			f.removed = append(f.removed, fmt.Sprint(worker["sshHost"]))
			f.removedAt = time.Now()
			f.workers = append(f.workers[:i], f.workers[i+1:]...)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
		case http.MethodPut:
			var body struct {
				Server map[string]any `json:"server"`
			}
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)

				return
			}
			if name, ok := body.Server["name"].(string); ok {
				worker["name"] = name
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "server": worker})
		}

		return
	}
	w.WriteHeader(http.StatusNotFound)
	_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "msg": "Server not found"})
}

// startMaintenanceJob puts a host in the state a running maintenance-mode
// job leaves it in: status maintenancing, flag off, the job queued.
func (f *fakeAppliance) startMaintenanceJob(host string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, worker := range f.workers {
		if worker["sshHost"] == host {
			worker["status"] = "maintenancing"
			worker["_maintenanceQueued"] = true
		}
	}
}

// dropWorker removes a worker as if someone had removed it in Morpheus.
// addUnmanagedWorker adds a provisioned worker outside Terraform, as a
// person would through the UI; on an SDN-enabled cluster the plugin has
// onboarded it.
func (f *fakeAppliance) addUnmanagedWorker(host string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.addWorker("manual-"+host, host, "provisioned")
	f.registerSDN(f.workers[len(f.workers)-1])
}

// registerSDN records that the SDN plugin has finished onboarding a host.
func (f *fakeAppliance) registerSDN(worker map[string]any) {
	if !f.sdn {
		return
	}
	if f.sdnRegistered == nil {
		f.sdnRegistered = map[string]bool{}
	}
	f.sdnRegistered[fmt.Sprint(worker["id"])] = true
}

// registerSDNHost is registerSDN for a test, by the host's address: what an
// operator's recovery with the SDN plugin achieves.
func (f *fakeAppliance) registerSDNHost(host string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, worker := range f.workers {
		if worker["sshHost"] == host {
			f.registerSDN(worker)
		}
	}
}

// stampSDN adds to a host record, as GET /api/servers/{id} returns it, the
// keys the SDN plugin writes once it has onboarded the host. An added host
// is onboarded in the background: its keys appear after sdnOnboardReads
// reads, never when sdnOnboardFails; with sdnPreflightAlarm the plugin
// raises its alarm on the first read instead.
func (f *fakeAppliance) stampSDN(server map[string]any) {
	if !f.sdn {
		return
	}
	id := fmt.Sprint(server["id"])
	if !f.sdnRegistered[id] {
		if f.sdnReads == nil {
			f.sdnReads = map[string]int{}
		}
		f.sdnReads[id]++
		switch {
		case f.sdnPreflightAlarm:
			if f.sdnReads[id] == 1 {
				f.alarms = append(f.alarms, map[string]any{
					"id": 900 + len(f.alarms), "name": "SDN Dataplane Pre-flight Failure on " + fmt.Sprint(server["name"]),
					"category": "sdn.alarm.7", "refType": "NetworkServer", "refId": 7, "status": "error",
					"statusMessage": fmt.Sprintf("Host %v: Interface vhost0 has unsupported driver tun", server["name"]),
					"startDate":     time.Now().UTC().Format("2006-01-02T15:04:05Z0700"), "active": true, "acknowledged": false,
				})
			}

			return
		case f.sdnOnboardFails, f.sdnReads[id] <= f.sdnOnboardReads:
			return
		}
		f.registerSDN(server)
	}

	config := map[string]any{}
	if shared, ok := server["config"].(map[string]any); ok {
		for key, value := range shared {
			config[key] = value
		}
	}
	config["vtep_ip"] = "10.30.0." + id
	config["sdn_hostname"] = server["name"]
	config["sdn_installed_controller_id"] = "7"
	config["sdn_installed_controller_version"] = "9.1.0"
	config["sdn_installed_plugin_version"] = "1.1.0"
	config["sdn_installed_stamped_at"] = "2026-11-25T12:00:00Z"
	config["sdn_memory_reserved"] = 5368709120.0
	server["config"] = config
}

func (f *fakeAppliance) dropWorker(host string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for i, worker := range f.workers {
		if worker["sshHost"] == host {
			f.workers = append(f.workers[:i], f.workers[i+1:]...)
			f.droppedAt, f.listedAfterDrop = time.Now(), time.Time{}

			return
		}
	}
}

func (f *fakeAppliance) expectWorkers(want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()

		hosts := make([]string, 0, len(f.workers))
		for _, worker := range f.workers {
			hosts = append(hosts, fmt.Sprint(worker["sshHost"]))
		}

		if got := strings.Join(hosts, ","); got != want {
			return fmt.Errorf("workers = %s, want %s", got, want)
		}

		return nil
	}
}
