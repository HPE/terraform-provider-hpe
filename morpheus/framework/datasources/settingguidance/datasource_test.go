// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package settingguidance_test

import (
	"context"
	"fmt"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers/capabilities"
	"github.com/HPE/terraform-provider-hpe/provider/adapter"
)

const addr = "data.hpe_morpheus_setting_guidance.current"

// TestAccMorpheusSettingGuidanceDataSource reads the appliance's guidance
// settings and checks every attribute against a direct read of the API. The
// settings are not changed: they are appliance-wide, and the resource's own
// tests cover writing them.
func TestAccMorpheusSettingGuidanceDataSource(t *testing.T) {
	defer testhelpers.RecordResult(t)
	capabilities.MustHaveOrSkip(t, capabilities.All)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, adapter.NewMorpheus(), nil),
		Steps: []resource.TestStep{
			{
				Config: testhelpers.ProviderBlock() + `
data "hpe_morpheus_setting_guidance" "current" {}
`,
				Check: matchesAPI(t),
			},
		},
	})
}

// matchesAPI compares the state with GET /api/guidance-settings, attribute by
// attribute; a threshold the appliance reports as null must be absent.
func matchesAPI(t *testing.T) resource.TestCheckFunc {
	t.Helper()

	return func(s *terraform.State) error {
		client, err := testhelpers.NewClientForServer(context.Background(), "")
		if err != nil {
			return err
		}

		read, _, err := client.GuidanceSettingsAPI.GetGuidanceSettings(context.Background()).Execute()
		if err != nil {
			return fmt.Errorf("GET /api/guidance-settings: %w", err)
		}

		if read == nil || read.GuidanceSettings == nil {
			return fmt.Errorf("GET /api/guidance-settings: no guidanceSettings in the response")
		}

		rs, ok := s.RootModule().Resources[addr]
		if !ok {
			return fmt.Errorf("%s not in state", addr)
		}

		g := read.GuidanceSettings
		want := map[string]sdk.NullableInt32{
			"power_settings_average_cpu":          g.CpuAvgCutoffPower,
			"power_settings_maximum_cpu":          g.CpuMaxCutoffPower,
			"power_settings_network_threshold":    g.NetworkCutoffPower,
			"cpu_upsize_average_cpu":              g.CpuUpAvgStandardCutoffRightSize,
			"cpu_upsize_maximum_cpu":              g.CpuUpMaxStandardCutoffRightSize,
			"memory_upsize_minimum_free_memory":   g.MemoryUpAvgStandardCutoffRightSize,
			"memory_downsize_average_free_memory": g.MemoryDownAvgStandardCutoffRightSize,
			"memory_downsize_maximum_free_memory": g.MemoryDownMaxStandardCutoffRightSize,
		}

		for attr, n := range want {
			got, present := rs.Primary.Attributes[attr]

			if !n.IsSet() || n.Get() == nil {
				if present {
					return fmt.Errorf("%s = %q in state; the API reports it null", attr, got)
				}

				continue
			}

			if exp := strconv.FormatInt(int64(*n.Get()), 10); got != exp {
				return fmt.Errorf("%s = %q in state; the API reports %s", attr, got, exp)
			}
		}

		return nil
	}
}
