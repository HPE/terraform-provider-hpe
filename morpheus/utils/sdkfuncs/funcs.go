// (C) Copyright 2025-2026 Hewlett Packard Enterprise Development LP

package sdkfuncs

import sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"

// Cloud

func NewAwsCloudConfig(endpoint string) *sdk.AddCloudsRequestZoneConfigAnyOf {
	cfg := &sdk.AddCloudsRequestZoneConfigAnyOf{}
	cfg.Endpoint = endpoint

	return cfg
}

func NewAzureCloudConfig() *sdk.AddCloudsRequestZoneConfigAnyOf1 {
	return &sdk.AddCloudsRequestZoneConfigAnyOf1{}
}

func NewHvmCloudConfig() *sdk.AddCloudsRequestZoneConfigAnyOf2 {
	return &sdk.AddCloudsRequestZoneConfigAnyOf2{}
}

func NewVmwareCloudConfig(apiUrl, apiVersion, datacenter string) *sdk.AddCloudsRequestZoneConfigAnyOf3 {
	cfg := &sdk.AddCloudsRequestZoneConfigAnyOf3{}
	cfg.ApiUrl = apiUrl
	cfg.ApiVersion = apiVersion
	cfg.Datacenter = datacenter

	return cfg
}

// Cluster

func NewHvmClusterServerConfig() *sdk.AddClusterRequestClusterServerConfigAnyOfOneOf6 {
	return &sdk.AddClusterRequestClusterServerConfigAnyOfOneOf6{}
}

func NewHvmClusterServerConfigAsAnyOf(
	cfg *sdk.AddClusterRequestClusterServerConfigAnyOfOneOf6,
) sdk.AddClusterRequestClusterServerConfigAnyOf {
	return sdk.AddClusterRequestClusterServerConfigAnyOf{
		AddClusterRequestClusterServerConfigAnyOfOneOf6: cfg,
	}
}

// NewHvmWorkerServerConfig returns the typed server.config variant of a
// cluster Add Worker call for an HVM hypervisor: the same settings an HVM
// cluster create sends for its servers.
func NewHvmWorkerServerConfig() *sdk.AddClusterWorkerRequestServerConfigAnyOfOneOf6 {
	return &sdk.AddClusterWorkerRequestServerConfigAnyOfOneOf6{}
}

func NewHvmWorkerServerConfigAsAnyOf(
	cfg *sdk.AddClusterWorkerRequestServerConfigAnyOfOneOf6,
) sdk.AddClusterWorkerRequestServerConfig {
	return sdk.AddClusterWorkerRequestServerConfig{
		AddClusterWorkerRequestServerConfigAnyOf: &sdk.AddClusterWorkerRequestServerConfigAnyOf{
			AddClusterWorkerRequestServerConfigAnyOfOneOf6: cfg,
		},
	}
}

// NewHksClusterServerConfig returns the typed server.config variant of an
// HKS cluster create ("Configuration for HKS cluster servers").
func NewHksClusterServerConfig() *sdk.AddClusterRequestClusterServerConfigAnyOfOneOf4 {
	return &sdk.AddClusterRequestClusterServerConfigAnyOfOneOf4{}
}

func NewHksClusterServerConfigAsAnyOf(
	cfg *sdk.AddClusterRequestClusterServerConfigAnyOfOneOf4,
) sdk.AddClusterRequestClusterServerConfigAnyOf {
	return sdk.AddClusterRequestClusterServerConfigAnyOf{
		AddClusterRequestClusterServerConfigAnyOfOneOf4: cfg,
	}
}
