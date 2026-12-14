// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package settingguidance_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	fwprovider "github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/HPE/terraform-provider-hpe/morpheus"
	"github.com/HPE/terraform-provider-hpe/morpheus/model"
	"github.com/HPE/terraform-provider-hpe/morpheus/testhelpers"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/clientfactory"
	"github.com/HPE/terraform-provider-hpe/provider/adapter"
)

// TestUnitSettingGuidanceMapping pins the mapping of the API's guidanceSettings
// object onto the attributes, including a threshold the appliance reports as
// null (absent in state), against a fake appliance.
func TestUnitSettingGuidanceMapping(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		switch r.URL.Path {
		case "/api/whoami":
			_ = json.NewEncoder(w).Encode(map[string]any{"user": map[string]any{"id": 1, "username": "fake"}})
		case "/api/guidance-settings":
			if r.Method != http.MethodGet {
				http.Error(w, "method", http.StatusMethodNotAllowed)

				return
			}

			_ = json.NewEncoder(w).Encode(map[string]any{"guidanceSettings": map[string]any{
				"cpuAvgCutoffPower":                    75,
				"cpuMaxCutoffPower":                    500,
				"networkCutoffPower":                   nil, // unset on the appliance
				"cpuUpAvgStandardCutoffRightSize":      50,
				"cpuUpMaxStandardCutoffRightSize":      99,
				"memoryUpAvgStandardCutoffRightSize":   10,
				"memoryDownAvgStandardCutoffRightSize": 60,
				"memoryDownMaxStandardCutoffRightSize": 30,
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.GetAccTestFactories(t, newTestProvider(), nil),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
provider "hpe" {
  morpheus {
    url          = %q
    access_token = "fake-token"
    insecure     = true
  }
}

data "hpe_morpheus_setting_guidance" "current" {}
`, srv.URL),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "power_settings_average_cpu", "75"),
					resource.TestCheckResourceAttr(addr, "power_settings_maximum_cpu", "500"),
					resource.TestCheckNoResourceAttr(addr, "power_settings_network_threshold"),
					resource.TestCheckResourceAttr(addr, "cpu_upsize_average_cpu", "50"),
					resource.TestCheckResourceAttr(addr, "cpu_upsize_maximum_cpu", "99"),
					resource.TestCheckResourceAttr(addr, "memory_upsize_minimum_free_memory", "10"),
					resource.TestCheckResourceAttr(addr, "memory_downsize_average_free_memory", "60"),
					resource.TestCheckResourceAttr(addr, "memory_downsize_maximum_free_memory", "30"),
				),
			},
		},
	})
}

func newTestProvider() fwprovider.Provider {
	inner := &morpheus.MorpheusProvider{
		NewClientFactory: func(m model.MorpheusProviderModel) *clientfactory.ClientFactory {
			return clientfactory.New(m)
		},
	}

	return adapter.NewAdaptedProvider(inner)
}
