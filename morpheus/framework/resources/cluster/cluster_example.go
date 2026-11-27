// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster

import (
	"fmt"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
)

//go:generate ../../../../bin/render -out examples/resources/morpheus_cluster/example_hvm.tf example_hvm.tf.tmpl Name "TestCluster" Description "A test HVM cluster" CloudId "1" GroupId "1" LayoutId "2" CreateUser "false" DynamicPlacement "false" CpuArch "x86_64" CpuModel "host-model" PowerPolicy "balanced" ServicePlanId "1" SshPort "22" SshUsername "user" SshKeyPairId "1" SshHost1Name "host1" SshHost1Ip "10.0.0.1" SshHost2Name "host2" SshHost2Ip "10.0.0.2" SshHost3Name "host3" SshHost3Ip "10.0.0.3" ManagementNetInterface "eth0" Visibility "private" Tag1Name "source" Tag1Value "terraform" Tag2Name "environment" Tag2Value "example" Label1 "terraform" Label2 "example"

//go:generate ../../../../bin/render -out examples/resources/morpheus_cluster/example_external_kubernetes.tf example_external_kubernetes.tf.tmpl ResourceName "example_external_kubernetes" Name "my-k8s" Description "An existing Kubernetes cluster registered with Morpheus" CloudId "1" GroupId "1" LayoutName "External Kubernetes 1.33" ServicePlanName "Default External" ApiUrl "https://10.0.0.5:6443" TokenVariable "k8s_api_token"

//go:generate ../../../../bin/render -out examples/resources/morpheus_cluster/example_generic_hvm.tf example_generic_hvm.tf.tmpl Name "TestCluster" Description "A HVM cluster created with a dynamic config" CloudId "1" GroupId "1" LayoutId "2" ClusterTypeCode "mvm-cluster" ServicePlanId "1" SshPort "22" SshUsername "user" SshKeyPairId "1" SshHost1Name "host1" SshHost1Ip "10.0.0.1" SshHost2Name "host2" SshHost2Ip "10.0.0.2" SshHost3Name "host3" SshHost3Ip "10.0.0.3" ManagementNetInterface "eth0" Visibility "private" Tag1Name "source" Tag1Value "terraform" Tag2Name "environment" Tag2Value "example" Label1 "terraform" Label2 "example"

//go:generate ../../../../bin/render -out examples/resources/morpheus_cluster/example_hks.tf example_hks_manual.tf.tmpl Name "hks-cluster" Description "An HKS cluster on existing machines" CloudId "1" GroupId "1" LayoutId "162" MasterHosts "\"192.0.2.11\"" WorkerHosts "\"192.0.2.21\", \"192.0.2.22\", \"192.0.2.23\"" ImageServerEnabled "false" ServicePlanId "1" SshUsername "ubuntu" SshKeyPairId "1"

//go:generate ../../../../bin/render -out examples/resources/morpheus_cluster/example_hks_hybrid_ha.tf example_hks.tf.tmpl Name "hks-hybrid-ha" Description "An HKS Hybrid HA cluster on existing machines" CloudId "1" GroupId "1" LayoutId "146" MasterHosts "\"192.0.2.11\", \"192.0.2.12\", \"192.0.2.13\"" WorkerHosts "\"192.0.2.21\"" ImageServerEnabled "true" ClusterRepoAccountId "1" LoadBalancerId "1" VipAddress "192.0.2.10" VipPoolId "1" ServicePlanId "1" SshUsername "ubuntu" SshKeyPairId "1"

// RenderClusterHKSConfig renders the HKS example. MasterHosts and WorkerHosts
// are HCL list bodies, such as `"192.0.2.11", "192.0.2.12"`. VipAddress selects
// the Hybrid HA example; otherwise the standard Manual example is used.
func RenderClusterHKSConfig(t *testing.T, overrides map[string]string) (string, error) {
	t.Helper()

	defaults := map[string]string{
		"Name":                 "hks-cluster",
		"Description":          "An HKS cluster on existing machines",
		"CloudId":              "1",
		"GroupId":              "1",
		"LayoutId":             "162",
		"MasterHosts":          `"192.0.2.11"`,
		"WorkerHosts":          `"192.0.2.21", "192.0.2.22", "192.0.2.23"`,
		"ServicePlanId":        "1",
		"SshUsername":          "ubuntu",
		"SshKeyPairId":         "1",
		"ClusterRepoAccountId": "null",
		"LoadBalancerId":       "null",
		"ImageServerEnabled":   "false",
	}

	var args []string
	for key, value := range testhelpers.MergeOverrides(defaults, overrides) {
		args = append(args, key, value)
	}

	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		return "", fmt.Errorf("unable to get current file path")
	}

	templateName := "example_hks_manual.tf.tmpl"
	if overrides["VipAddress"] != "" {
		templateName = "example_hks.tf.tmpl"
	}

	return testhelpers.RenderExample(t, filepath.Join(filepath.Dir(filename), templateName), args...)
}

func RenderClusterHvmConfig(t *testing.T, overrides map[string]string) (string, error) {
	t.Helper()

	defaults := map[string]string{
		"Name":                   "TestCluster",
		"Description":            "A test HVM cluster",
		"CloudId":                "1",
		"GroupId":                "1",
		"LayoutId":               "2",
		"CreateUser":             "false",
		"DynamicPlacement":       "false",
		"CpuArch":                "x86_64",
		"CpuModel":               "host-model",
		"PowerPolicy":            "balanced",
		"ServicePlanId":          "1",
		"SshPort":                "22",
		"SshUsername":            "user",
		"SshKeyPairId":           "1",
		"SshHost1Name":           "host1",
		"SshHost1Ip":             "10.0.0.1",
		"SshHost2Name":           "host2",
		"SshHost2Ip":             "10.0.0.2",
		"SshHost3Name":           "host3",
		"SshHost3Ip":             "10.0.0.3",
		"ManagementNetInterface": "eth0",
		"Visibility":             "private",
		"Tag1Name":               "source",
		"Tag1Value":              "terraform",
		"Tag2Name":               "environment",
		"Tag2Value":              "example",
		"Label1":                 "terraform",
		"Label2":                 "example",
	}

	for key, value := range overrides {
		defaults[key] = value
	}

	var args []string
	for key, value := range defaults {
		args = append(args, key, value)
	}

	// Get the directory where this source file is located
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		return "", fmt.Errorf("unable to get current file path")
	}
	dir := filepath.Dir(filename)
	templatePath := filepath.Join(dir, "example_hvm.tf.tmpl")

	return testhelpers.RenderExample(
		t,
		templatePath,
		args...,
	)
}

func RenderClusterGenericConfig(t *testing.T, overrides map[string]string) (string, error) {
	t.Helper()

	defaults := map[string]string{
		"Name":                   "TestCluster",
		"Description":            "A HVM cluster created with a dynamic config",
		"CloudId":                "1",
		"GroupId":                "1",
		"LayoutId":               "2",
		"ClusterTypeCode":        "mvm-cluster",
		"ServicePlanId":          "1",
		"SshPort":                "22",
		"SshUsername":            "user",
		"SshKeyPairId":           "1",
		"ManagementNetInterface": "eth0",
		"SshHost1Name":           "host1",
		"SshHost1Ip":             "10.0.0.1",
		"SshHost2Name":           "host2",
		"SshHost2Ip":             "10.0.0.2",
		"SshHost3Name":           "host3",
		"SshHost3Ip":             "10.0.0.3",
		"Visibility":             "private",
		"Tag1Name":               "source",
		"Tag1Value":              "terraform",
		"Tag2Name":               "environment",
		"Tag2Value":              "example",
		"Label1":                 "terraform",
		"Label2":                 "example",
	}

	for key, value := range overrides {
		defaults[key] = value
	}

	var args []string
	for key, value := range defaults {
		args = append(args, key, value)
	}

	// Get the directory where this source file is located
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		return "", fmt.Errorf("unable to get current file path")
	}
	dir := filepath.Dir(filename)
	templatePath := filepath.Join(dir, "example_generic_hvm.tf.tmpl")

	return testhelpers.RenderExample(
		t,
		templatePath,
		args...,
	)
}

// RenderClusterExternalKubernetesConfig renders the external Kubernetes
// registration example with the given overrides.
func RenderClusterExternalKubernetesConfig(t *testing.T, overrides map[string]string) (string, error) {
	t.Helper()

	//nolint:gosec // example values, not credentials
	defaults := map[string]string{
		"ResourceName":    "example_external_kubernetes",
		"Name":            "my-k8s",
		"Description":     "An existing Kubernetes cluster registered with Morpheus",
		"CloudId":         "1",
		"GroupId":         "1",
		"LayoutName":      "External Kubernetes 1.33",
		"ServicePlanName": "Default External",
		"ApiUrl":          "https://10.0.0.5:6443",
		"TokenVariable":   "k8s_api_token",
	}

	for key, value := range overrides {
		defaults[key] = value
	}

	var args []string
	for key, value := range defaults {
		args = append(args, key, value)
	}

	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		return "", fmt.Errorf("unable to get current file path")
	}
	dir := filepath.Dir(filename)
	templatePath := filepath.Join(dir, "example_external_kubernetes.tf.tmpl")

	return testhelpers.RenderExample(
		t,
		templatePath,
		args...,
	)
}
