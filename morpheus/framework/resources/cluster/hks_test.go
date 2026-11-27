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
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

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
						Config:           hksConfig(url, layout, "renamed", "", workers),
						ConfigPlanChecks: expectInPlace(),
						Check:            resource.TestCheckNoResourceAttr(hksResourceName, "description"),
					},
					{
						// Replacing a worker's address swaps that worker in place.
						Config:           hksConfig(url, layout, "renamed", "", swapped),
						ConfigPlanChecks: expectInPlace(),
						Check:            appliance.expectWorkers(swapped),
					},
					{
						// Any other bootstrap change, such as a master address, replaces the cluster.
						Config: strings.Replace(hksConfig(url, layout, "renamed", "", swapped),
							`"192.0.2.11"`, `"192.0.2.19"`, 1),
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{
								plancheck.ExpectResourceAction(hksResourceName, plancheck.ResourceActionDestroyBeforeCreate),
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
				// Remove a middle worker: exactly that node goes.
				Config:           hksConfig(url, hksSingle, "hks", "test", "192.0.2.21,192.0.2.23,192.0.2.24"),
				ConfigPlanChecks: expectInPlace(),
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
				ConfigPlanChecks: expectInPlace(),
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
				ConfigPlanChecks: expectInPlace(),
				Check:            appliance.expectWorkers("192.0.2.21,192.0.2.24,192.0.2.25,192.0.2.23"),
			},
			{
				PreConfig:   func() { appliance.failHost = "192.0.2.26" },
				Config:      hksConfig(url, hksSingle, "hks", "test", "192.0.2.21,192.0.2.23,192.0.2.24,192.0.2.25,192.0.2.26"),
				ExpectError: regexp.MustCompile(`reached status failed`),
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
// worker_hosts_all is recorded as the configured worker_hosts, with a
// warning, and the next refresh reads the appliance's workers. The failure
// is armed to land on exactly that read: the one after the list that
// satisfied the create wait or the add-worker wait. An unmanaged worker
// makes the appliance's list one longer than the configured one, so the
// recorded count tells which list was used.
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
				// read after it fails.
				PreConfig: func() {
					appliance.workerListOutcomes = nil
					appliance.failWorkerListAfterAdd = true
				},
				Config:           hksConfig(url, hksSingle, "hks", "test", "192.0.2.21,192.0.2.22,192.0.2.23,192.0.2.24"),
				ConfigPlanChecks: expectInPlace(),
				Check: resource.ComposeTestCheckFunc(
					appliance.expectWorkers("192.0.2.21,192.0.2.22,192.0.2.23,192.0.2.30,192.0.2.24"),
					resource.TestCheckResourceAttr(hksResourceName, "config_hks.manual.worker_hosts.#", "4"),
					resource.TestCheckResourceAttr(hksResourceName, "config_hks.manual.worker_hosts_all.#", "4"),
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
				PreConfig:   func() { appliance.drainOnly = 100 },
				Config:      hksConfig(url, hksSingle, "hks", "test", hksWorkerHosts(3)),
				ExpectError: regexp.MustCompile(`accepted\s+the\s+removal\s+2\s+times`),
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

	mu      sync.Mutex
	cluster map[string]any
	workers []map[string]any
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
	added              []map[string]any
	removed            []string
	clusterReads       int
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
	case strings.HasPrefix(req.URL.Path, "/api/servers/") && req.Method == http.MethodGet:
		// No SSH password hash is exposed by this fake appliance.
		_, _ = w.Write([]byte(`{"server":{}}`))
	case req.URL.Path == "/api/service-plans/1" && req.Method == http.MethodGet:
		_, _ = w.Write([]byte(`{"servicePlan":{"id":1,"provisionType":{"code":"manual"}}}`))
	case strings.HasPrefix(req.URL.Path, "/api/library/cluster-layouts/") && req.Method == http.MethodGet:
		f.serveLayout(w)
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
	data, err := os.ReadFile(filepath.Join("testdata", "hks_layout_"+f.layout.kind+".json"))
	if err != nil {
		f.t.Errorf("read layout fixture: %v", err)
		w.WriteHeader(http.StatusInternalServerError)

		return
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
		"id": 100 + f.nextServerID, "name": name, "sshHost": host,
		"internalIp": host, "externalIp": host, "status": status,
	})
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

		host, _ := body.Server["sshHost"].(string)
		status := "provisioned"
		if host == f.failHost {
			status = "failed"
		}
		f.addWorker(fmt.Sprint(body.Server["name"]), host, status)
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
				if f.drainOnly > 0 {
					// Drained, cordoned, still in the cluster.
					f.drainOnly--
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true})

					return
				}
				f.removed = append(f.removed, fmt.Sprint(worker["sshHost"]))
				f.workers = append(f.workers[:i], f.workers[i+1:]...)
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

// dropWorker removes a worker as if someone had removed it in Morpheus.
// addUnmanagedWorker adds a provisioned worker outside Terraform, as a
// person would through the UI.
func (f *fakeAppliance) addUnmanagedWorker(host string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.addWorker("manual-"+host, host, "provisioned")
}

func (f *fakeAppliance) dropWorker(host string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for i, worker := range f.workers {
		if worker["sshHost"] == host {
			f.workers = append(f.workers[:i], f.workers[i+1:]...)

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
