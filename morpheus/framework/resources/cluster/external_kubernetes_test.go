// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster_test

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/cluster"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers/capabilities"
	"github.com/HPE/terraform-provider-hpe/provider/adapter"
)

// TestAccMorpheusClusterExternalKubernetes registers an existing Kubernetes
// cluster with the appliance through config_external_kubernetes, checks the
// registration converges with no diff and that the credentials never reach
// state, then destroys it -- which must unregister the cluster and leave the
// Kubernetes cluster itself running (a second registration in the same test
// proves it is still reachable).
func TestAccMorpheusClusterExternalKubernetes(t *testing.T) {
	defer testhelpers.RecordResult(t)

	capabilities.MustHaveOrSkip(t, capabilities.KubernetesCluster)

	if testing.Short() {
		t.Skip("Skipping slow test in short mode")
	}

	apiURL := testhelpers.ExternalK8sAPIURL(t)
	_ = testhelpers.ExternalK8sAPIToken(t) // reaches Terraform through TF_VAR_<TokenVariable>

	const tokenVariable = "testacc_morpheus_k8s_api_token"

	providerConfig := testhelpers.ProviderBlock()
	name := strings.ToLower(acctest.RandomWithPrefix("tfacc-ext-k8s"))

	render := func(resourceName, name string) string {
		cfg, err := cluster.RenderClusterExternalKubernetesConfig(t, map[string]string{
			"ResourceName":  resourceName,
			"Name":          name,
			"CloudId":       testhelpers.ExternalK8sCloudID("1"),
			"GroupId":       testhelpers.ExternalK8sGroupID("1"),
			"ApiUrl":        apiURL,
			"TokenVariable": tokenVariable,
		})
		if err != nil {
			t.Fatal(err)
		}

		return cfg
	}

	first := render("first", name)
	addr := "hpe_morpheus_cluster.first"
	secondName := name + "-2"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: providerConfig + first,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(addr, "id"),
					resource.TestCheckResourceAttr(addr, "name", name),
					resource.TestCheckResourceAttr(addr, "cluster_type_code", "external-kubernetes-cluster"),
					resource.TestCheckResourceAttr(addr, "config_external_kubernetes.api_url", apiURL),
					// Write-only values are never in state.
					resource.TestCheckNoResourceAttr(addr, "config_external_kubernetes.api_token_wo"),
					resource.TestCheckNoResourceAttr(addr, "config_external_kubernetes.service_access_wo"),
					resource.TestCheckResourceAttrSet(addr, "write_only_revision"),
					// The generic config map is not populated for a typed block.
					resource.TestCheckNoResourceAttr(addr, "config"),
					resource.TestMatchResourceAttr(addr, "service_url", regexp.MustCompile(`^https?://`)),
				),
			},
			{
				ResourceName:            addr,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"write_only_revision"},
			},
			{
				Config:             providerConfig + first,
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
			},
			{
				Config: providerConfig,
				Check:  checkNoClusterNamed(t, name),
			},
			{
				Config: providerConfig + render("second", secondName),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("hpe_morpheus_cluster.second", "id"),
					resource.TestCheckResourceAttr("hpe_morpheus_cluster.second", "name", secondName),
					checkNoClusterNamed(t, name),
				),
			},
		},
	})
}

// checkNoClusterNamed asserts that no cluster with the given name is left on
// the appliance, so the previous registration was really removed by the
// destroy rather than left behind.
func checkNoClusterNamed(t *testing.T, name string) resource.TestCheckFunc {
	t.Helper()

	return func(_ *terraform.State) error {
		client, err := testhelpers.NewClientForServer(context.Background(), "")
		if err != nil {
			return err
		}

		resp, _, err := client.ClustersAPI.ListClusters(context.Background()).Name(name).Max(50).Execute()
		if err != nil {
			return err
		}

		var ids []string
		for _, c := range resp.Clusters {
			if c.Id != nil && c.Name != nil && *c.Name == name {
				ids = append(ids, strconv.FormatInt(*c.Id, 10))
			}
		}

		if len(ids) != 0 {
			return fmt.Errorf("clusters named %q still registered: %v", name, ids)
		}

		return nil
	}
}
