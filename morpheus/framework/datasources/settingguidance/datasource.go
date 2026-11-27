// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

// Package settingguidance reads the appliance's guidance settings: the
// thresholds the guidance discovery uses for its power (shutdown) and
// right-size recommendations. A singleton with no arguments; the attributes
// are those of the hpe_morpheus_setting_guidance resource, read-only.
package settingguidance

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/configure"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/errfmt"
)

const summary = "read setting_guidance data source"

var _ datasource.DataSource = &DataSource{}

func NewDataSource() datasource.DataSource {
	return &DataSource{}
}

type DataSource struct {
	configure.DataSourceWithMorpheusConfigure
}

func (d *DataSource) Metadata(
	_ context.Context,
	req datasource.MetadataRequest,
	resp *datasource.MetadataResponse,
) {
	resp.TypeName = req.ProviderTypeName + "_setting_guidance"
}

func (d *DataSource) Schema(
	ctx context.Context,
	_ datasource.SchemaRequest,
	resp *datasource.SchemaResponse,
) {
	resp.Schema = SettingGuidanceDataSourceSchema(ctx)
}

func (d *DataSource) Read(
	ctx context.Context,
	req datasource.ReadRequest,
	resp *datasource.ReadResponse,
) {
	var data SettingGuidanceModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	client, err := d.NewClient(ctx)
	if err != nil {
		resp.Diagnostics.AddError("creating client failed", err.Error())

		return
	}

	read, hresp, err := client.GuidanceSettingsAPI.GetGuidanceSettings(ctx).Execute()
	if err := errfmt.CheckResponse(err, hresp); err != nil {
		resp.Diagnostics.AddError(summary, err.Error())

		return
	}

	if read == nil || read.GuidanceSettings == nil {
		resp.Diagnostics.AddError(summary, "the response carried no guidanceSettings object")

		return
	}

	fill(&data, read.GuidanceSettings)

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// fill maps the API's guidanceSettings object onto the model, attribute names
// as the hpe_morpheus_setting_guidance resource has them. A threshold the
// appliance reports as null is null.
func fill(m *SettingGuidanceModel, s *sdk.GetGuidanceSettings200ResponseGuidanceSettings) {
	m.PowerSettingsAverageCpu = nullableInt(s.CpuAvgCutoffPower)
	m.PowerSettingsMaximumCpu = nullableInt(s.CpuMaxCutoffPower)
	m.PowerSettingsNetworkThreshold = nullableInt(s.NetworkCutoffPower)
	m.CpuUpsizeAverageCpu = nullableInt(s.CpuUpAvgStandardCutoffRightSize)
	m.CpuUpsizeMaximumCpu = nullableInt(s.CpuUpMaxStandardCutoffRightSize)
	m.MemoryUpsizeMinimumFreeMemory = nullableInt(s.MemoryUpAvgStandardCutoffRightSize)
	m.MemoryDownsizeAverageFreeMemory = nullableInt(s.MemoryDownAvgStandardCutoffRightSize)
	m.MemoryDownsizeMaximumFreeMemory = nullableInt(s.MemoryDownMaxStandardCutoffRightSize)
}

func nullableInt(n sdk.NullableInt32) types.Int64 {
	if !n.IsSet() || n.Get() == nil {
		return types.Int64Null()
	}

	return types.Int64Value(int64(*n.Get()))
}
