// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster

import (
	"net/netip"
	"os"
	"strconv"
	"testing"

	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers/capabilities"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers/skip"
)

type hvmScaleEnv struct {
	clusterID int64
	address   netip.Addr
	spelling  string
	name      string
	password  string
}

// The former helper-level destructive test has been removed. Only the CLI
// harness may mutate a live cluster, with a separate write opt-in and proxy.
func hvmScaleEnvOrSkip(t *testing.T) hvmScaleEnv {
	t.Helper()
	capabilities.MustHaveOrSkip(t, capabilities.HVM)
	if testing.Short() || os.Getenv("TF_ACC") != "1" || skip.SkipByDefault(t) {
		t.Skip("live HVM test requires TF_ACC=1 and RUN_SKIPPED_BY_DEFAULT")
	}
	id, err := strconv.ParseInt(os.Getenv("TF_ACC_HVM_SCALE_CLUSTER_ID"), 10, 64)
	if err != nil || id <= 0 {
		t.Skip("TF_ACC_HVM_SCALE_CLUSTER_ID is required")
	}
	ip := os.Getenv("TF_ACC_HVM_SCALE_HOST_IP")
	address, ok := parseHostAddress(ip)
	if !ok {
		t.Skip("TF_ACC_HVM_SCALE_HOST_IP must name the approved host")
	}
	name := os.Getenv("TF_ACC_HVM_SCALE_HOST_NAME")
	if name == "" {
		t.Skip("TF_ACC_HVM_SCALE_HOST_NAME is required")
	}

	return hvmScaleEnv{clusterID: id, address: address, spelling: ip, name: name, password: os.Getenv("TF_ACC_HVM_SSH_PASSWORD")}
}
