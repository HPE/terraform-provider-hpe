// (C) Copyright 2025 Hewlett Packard Enterprise Development LP

package serviceplan

import (
	"context"
	"fmt"
	"net/http"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"

	"github.com/HPE/terraform-provider-hpe/morpheus/configure"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/clearable"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/errfmt"
	"github.com/HPE/terraform-provider-hpe/utils/cleanup"
	"github.com/HPE/terraform-provider-hpe/utils/convert"
	"github.com/HPE/terraform-provider-hpe/utils/schemadefaults"
)

// Ensure provider defined types fully satisfy framework interfaces.
var (
	_ resource.Resource                   = &Resource{}
	_ resource.ResourceWithImportState    = &Resource{}
	_ resource.ResourceWithValidateConfig = &Resource{}
)

func NewResource() resource.Resource {
	return &Resource{}
}

// Resource defines the resource implementation.
type Resource struct {
	configure.ResourceWithMorpheusConfigure
	resource.Resource
}

func (r *Resource) Metadata(
	_ context.Context,
	req resource.MetadataRequest,
	resp *resource.MetadataResponse,
) {
	resp.TypeName = req.ProviderTypeName + "_" + "service_plan"
}

func (r *Resource) Schema(
	ctx context.Context,
	_ resource.SchemaRequest,
	resp *resource.SchemaResponse,
) {
	resp.Schema = ServicePlanResourceSchema(ctx)
}

// populate service plan resource model with current API values. prior is the
// config_ranges the plan (on create and update) or the prior state (on a
// refresh; null on import) carries: it decides how an appliance ranges object
// with no value in it is read back.
func getServicePlanAsState(
	ctx context.Context,
	id int64,
	client *sdk.APIClient,
	prior ConfigRangesValue,
) (ServicePlanModel, bool, diag.Diagnostics) {
	var state ServicePlanModel
	var diags diag.Diagnostics

	sp, hresp, err := client.ServicePlansAPI.GetServicePlans(ctx, id).Execute()
	if errfmt.IsNotFound(hresp) {
		return state, false, diags
	}
	if err != nil || hresp.StatusCode != http.StatusOK || sp == nil {
		diags.AddError(
			"populate service plan resource",
			fmt.Sprintf("service plan %d GET failed", id)+errfmt.ErrMsg(err, hresp),
		)

		return state, false, diags
	}

	pricesetIDValues := []attr.Value{}
	for _, v := range sp.ServicePlan.PriceSets {
		pricesetIDValues = append(pricesetIDValues, convert.Int64ToType(v.Id))
	}

	pricesetIDSet, diags := types.SetValue(types.Int64Type, pricesetIDValues)
	if diags.HasError() {
		return state, false, diags
	}

	// config is defaulted to empty map by api
	apiConfig := sp.ServicePlan.Config
	// config top level fields moved to service plan top level
	state.StorageSizeType = convert.StrToType(apiConfig.StorageSizeType.Get())
	state.MemorySizeType = convert.StrToType(apiConfig.MemorySizeType.Get())

	if apiConfig.Ranges != nil {
		configRanges := map[string]attr.Value{}

		configRanges["min_storage"] = convert.Int64ToType(apiConfig.Ranges.MinStorage.Get())
		configRanges["max_storage"] = convert.Int64ToType(apiConfig.Ranges.MaxStorage.Get())
		configRanges["min_memory"] = convert.Int64ToType(apiConfig.Ranges.MinMemory.Get())
		configRanges["max_memory"] = convert.Int64ToType(apiConfig.Ranges.MaxMemory.Get())
		configRanges["min_cores"] = convert.Int64ToType(apiConfig.Ranges.MinCores.Get())
		configRanges["max_cores"] = convert.Int64ToType(apiConfig.Ranges.MaxCores.Get())
		configRanges["min_sockets"] = convert.Int64ToType(apiConfig.Ranges.MinSockets.Get())
		configRanges["max_sockets"] = convert.Int64ToType(apiConfig.Ranges.MaxSockets.Get())
		configRanges["min_cores_per_socket"] = convert.Int64ToType(
			apiConfig.Ranges.MinCoresPerSocket.Get(),
		)
		configRanges["max_cores_per_socket"] = convert.Int64ToType(
			apiConfig.Ranges.MaxCoresPerSocket.Get(),
		)
		configRanges["min_per_disk_size"] = convert.Int64ToType(
			apiConfig.Ranges.MinPerDiskSize.Get(),
		)
		configRanges["max_per_disk_size"] = convert.Int64ToType(
			apiConfig.Ranges.MaxPerDiskSize.Get(),
		)

		// After an edit in the Morpheus UI the plan's config.ranges is an
		// object whose members are all empty ("" or null): no range at all,
		// which a configuration that sets no config_ranges must read back as
		// null, not as a block of nulls (an inconsistent result after apply,
		// and a diff the resource cannot apply on refresh). MORPH-21044.
		//
		// A configuration that does set the block with every member null (an
		// empty block, or members that all evaluate to null) plans an object
		// of nulls, and must read that back: collapsing it to null would be
		// the same inconsistent result the other way round.
		if allNull(configRanges) && (prior.IsNull() || prior.IsUnknown()) {
			state.ConfigRanges = NewConfigRangesValueNull()
		} else {
			configRangesValue, diags := NewConfigRangesValue(
				ConfigRangesValue{}.AttributeTypes(ctx), configRanges,
			)
			if diags.HasError() {
				return state, false, diags
			}
			state.ConfigRanges = configRangesValue
		}
	} else if !prior.IsNull() && !prior.IsUnknown() {
		// No ranges object at all on the appliance, and a configured block:
		// the block reads back with every member null, so a block configured
		// that way matches and one with values shows them as to be set.
		nulls := map[string]attr.Value{}
		for name := range (ConfigRangesValue{}).AttributeTypes(ctx) {
			nulls[name] = types.Int64Null()
		}

		configRangesValue, diags := NewConfigRangesValue(ConfigRangesValue{}.AttributeTypes(ctx), nulls)
		if diags.HasError() {
			return state, false, diags
		}

		state.ConfigRanges = configRangesValue
	}

	state.PriceSetIds = pricesetIDSet
	state.Id = convert.Int64ToType(sp.ServicePlan.Id)
	state.Name = convert.StrToType(sp.ServicePlan.Name)
	state.Code = convert.StrToType(sp.ServicePlan.Code)
	state.MaxMemory = convert.Int64ToType(sp.ServicePlan.MaxMemory)
	state.MaxStorage = convert.Int64ToType(sp.ServicePlan.MaxStorage)
	state.MaxCores = convert.Int64ToType(sp.ServicePlan.MaxCores.Get())
	state.MaxCpu = convert.Int64ToType(sp.ServicePlan.MaxCpu.Get())
	state.MaxDisks = convert.Int64ToType(sp.ServicePlan.MaxDisks.Get())
	state.CoresPerSocket = convert.Int64ToType(sp.ServicePlan.CoresPerSocket.Get())
	state.CustomCores = convert.BoolToType(sp.ServicePlan.CustomCores)
	state.CustomCpu = convert.BoolToType(sp.ServicePlan.CustomCpu)
	state.CustomMaxMemory = convert.BoolToType(sp.ServicePlan.CustomMaxMemory.Get())
	state.CustomMaxStorage = convert.BoolToType(sp.ServicePlan.CustomMaxStorage.Get())
	state.AddVolumes = convert.BoolToType(sp.ServicePlan.AddVolumes.Get())
	state.Description = convert.StrToType(sp.ServicePlan.Description)
	state.SortOrder = convert.Int64ToType(sp.ServicePlan.SortOrder)

	if sp.ServicePlan.ProvisionType != nil {
		state.ProvisionTypeCode = convert.StrToType(sp.ServicePlan.ProvisionType.Code)
	}

	state.Visibility = convert.StrToType(sp.ServicePlan.Visibility)
	state.RegionCode = convert.StrToType(sp.ServicePlan.RegionCode.Get())
	state.Editable = convert.BoolToType(sp.ServicePlan.Editable)
	state.MaxGpus = convert.Int64ToType(sp.ServicePlan.MaxGpus.Get())
	state.CustomMaxDataStorage = convert.BoolToType(sp.ServicePlan.CustomMaxDataStorage.Get())
	state.LastUpdated = convert.TimeToType(sp.ServicePlan.LastUpdated)

	diags.Append(readPermissions(ctx, &state, sp.ServicePlan.Permissions)...)
	if diags.HasError() {
		return state, false, diags
	}

	return state, true, diags
}

// helper function to set provisionType in addServicePlan struct
func setProvisionTypeInCreate(
	ctx context.Context,
	client *sdk.APIClient,
	plan *ServicePlanModel,
	addServicePlan *sdk.AddServicePlansRequestServicePlan,
) error {
	provisionTypeCode := plan.ProvisionTypeCode.ValueString()

	pTypes, hresp, err := client.ProvisioningAPI.ListProvisionTypes(ctx).Code(
		provisionTypeCode,
	).Execute()
	if pTypes == nil || err != nil || hresp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET failed for provision type code %s: %s",
			provisionTypeCode, errfmt.ErrMsg(err, hresp))
	}

	var matchingProvisionTypes []sdk.
		ListProvisionTypes200ResponseAllOfProvisionTypesInner
	for _, pt := range pTypes.ProvisionTypes {
		if pt.Code != nil && *pt.Code == provisionTypeCode {
			matchingProvisionTypes = append(matchingProvisionTypes, pt)
		}
	}

	if len(matchingProvisionTypes) == 0 {
		return fmt.Errorf("provision type with code %s not found", provisionTypeCode)
	}

	if len(matchingProvisionTypes) > 1 {
		return fmt.Errorf("multiple provision types with code %s found", provisionTypeCode)
	}

	if matchingProvisionTypes[0].Id == nil {
		return fmt.Errorf("id not found for provision type with code %s", provisionTypeCode)
	}

	provisionType := sdk.AddServicePlansRequestServicePlanProvisionType{}
	provisionType.Id = *matchingProvisionTypes[0].Id
	addServicePlan.ProvisionType = provisionType

	return nil
}

// helper function to set provisionType in updateServicePlan struct
func setProvisionTypeInUpdate(
	ctx context.Context,
	client *sdk.APIClient,
	plan *ServicePlanModel,
	updateServicePlan *sdk.UpdateServicePlansRequestServicePlan,
) error {
	provisionTypeCode := plan.ProvisionTypeCode.ValueString()

	pTypes, hresp, err := client.ProvisioningAPI.ListProvisionTypes(ctx).Code(
		provisionTypeCode,
	).Execute()
	if pTypes == nil || err != nil || hresp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET failed for provision type code %s: %s",
			provisionTypeCode, errfmt.ErrMsg(err, hresp))
	}

	var matchingProvisionTypes []sdk.
		ListProvisionTypes200ResponseAllOfProvisionTypesInner
	for _, pt := range pTypes.ProvisionTypes {
		if pt.Code != nil && *pt.Code == provisionTypeCode {
			matchingProvisionTypes = append(matchingProvisionTypes, pt)
		}
	}

	if len(matchingProvisionTypes) == 0 {
		return fmt.Errorf("provision type with code %s not found", provisionTypeCode)
	}

	if len(matchingProvisionTypes) > 1 {
		return fmt.Errorf("multiple provision types with code %s found", provisionTypeCode)
	}

	if matchingProvisionTypes[0].Id == nil {
		return fmt.Errorf("id not found for provision type with code %s", provisionTypeCode)
	}

	provisionType := &sdk.UpdateServicePlansRequestServicePlanProvisionType{}
	provisionType.Id = *matchingProvisionTypes[0].Id
	updateServicePlan.ProvisionType = provisionType

	return nil
}

// setOptionalScalarsInCreate copies the optional scalar attributes of the plan
// into the create request. Every one of them is skipped when it is null OR
// unknown: max_cores, max_cpu, max_disks and sort_order are Optional+Computed,
// so when the configuration leaves them out their planned value is unknown,
// not null, and ValueInt64Pointer() on an unknown value yields a pointer to 0.
// Sending that 0 made Morpheus store maxDisks: 0 on the new plan, which its
// minDisks (defaults to 1) then turns into "Number of volumes must be between
// 1 and 0 for the selected plan" for every instance (MORPH-18341). Left unset,
// Morpheus keeps the attribute null, the same as a plan created in the UI.
func setOptionalScalarsInCreate(
	plan *ServicePlanModel,
	addServicePlan *sdk.AddServicePlansRequestServicePlan,
) {
	if !plan.Description.IsNull() && !plan.Description.IsUnknown() {
		addServicePlan.Description = plan.Description.ValueStringPointer()
	}

	if !plan.MaxCores.IsNull() && !plan.MaxCores.IsUnknown() {
		addServicePlan.MaxCores = plan.MaxCores.ValueInt64Pointer()
	}

	if !plan.MaxCpu.IsNull() && !plan.MaxCpu.IsUnknown() {
		addServicePlan.MaxCpu = plan.MaxCpu.ValueInt64Pointer()
	}

	if !plan.MaxDisks.IsNull() && !plan.MaxDisks.IsUnknown() {
		addServicePlan.MaxDisks = plan.MaxDisks.ValueInt64Pointer()
	}

	if !plan.CoresPerSocket.IsNull() && !plan.CoresPerSocket.IsUnknown() {
		addServicePlan.CoresPerSocket = plan.CoresPerSocket.ValueInt64Pointer()
	}

	if !plan.CustomCores.IsNull() && !plan.CustomCores.IsUnknown() {
		addServicePlan.CustomCores = plan.CustomCores.ValueBoolPointer()
	}

	if !plan.CustomCpu.IsNull() && !plan.CustomCpu.IsUnknown() {
		addServicePlan.CustomCpu = plan.CustomCpu.ValueBoolPointer()
	}

	if !plan.CustomMaxMemory.IsNull() && !plan.CustomMaxMemory.IsUnknown() {
		addServicePlan.CustomMaxMemory = plan.CustomMaxMemory.ValueBoolPointer()
	}

	if !plan.CustomMaxStorage.IsNull() && !plan.CustomMaxStorage.IsUnknown() {
		addServicePlan.CustomMaxStorage = plan.CustomMaxStorage.ValueBoolPointer()
	}

	if !plan.AddVolumes.IsNull() && !plan.AddVolumes.IsUnknown() {
		addServicePlan.AddVolumes = plan.AddVolumes.ValueBoolPointer()
	}

	if !plan.SortOrder.IsNull() && !plan.SortOrder.IsUnknown() {
		addServicePlan.SortOrder = plan.SortOrder.ValueInt64Pointer()
	}

	if !plan.Visibility.IsNull() && !plan.Visibility.IsUnknown() {
		addServicePlan.Visibility = plan.Visibility.ValueStringPointer()
	}

	if !plan.RegionCode.IsNull() && !plan.RegionCode.IsUnknown() {
		addServicePlan.RegionCode = plan.RegionCode.ValueStringPointer()
	}

	// Set on create only: an update does not bind it.
	if !plan.Editable.IsNull() && !plan.Editable.IsUnknown() {
		addServicePlan.Editable = plan.Editable.ValueBoolPointer()
	}

	if !plan.MaxGpus.IsNull() && !plan.MaxGpus.IsUnknown() {
		addServicePlan.MaxGpus = plan.MaxGpus.ValueInt64Pointer()
	}

	if !plan.CustomMaxDataStorage.IsNull() && !plan.CustomMaxDataStorage.IsUnknown() {
		addServicePlan.CustomMaxDataStorage = plan.CustomMaxDataStorage.ValueBoolPointer()
	}
}

// helper function to nest schema values into config struct. The memory
// ranges are sent as the appliance expects them; see memory_ranges.go.
func setConfigInCreate(
	ctx context.Context,
	client *sdk.APIClient,
	plan *ServicePlanModel,
	addServicePlan *sdk.AddServicePlansRequestServicePlan,
) error {
	config := &sdk.AddServicePlansRequestServicePlanConfig{}

	// top level fields first
	if !plan.StorageSizeType.IsNull() {
		config.StorageSizeType = plan.StorageSizeType.ValueStringPointer()
	}
	if !plan.MemorySizeType.IsNull() {
		config.MemorySizeType = plan.MemorySizeType.ValueStringPointer()
	}

	// ConfigRanges
	if !plan.ConfigRanges.IsNull() {
		ranges := &sdk.AddServicePlansRequestServicePlanConfigRanges{}

		minMemory, maxMemory, err := memoryRangesFor(ctx, client, plan)
		if err != nil {
			return err
		}
		ranges.MinMemory = minMemory
		ranges.MaxMemory = maxMemory

		if !plan.ConfigRanges.MinStorage.IsNull() {
			ranges.MinStorage = plan.ConfigRanges.MinStorage.ValueInt64Pointer()
		}
		if !plan.ConfigRanges.MaxStorage.IsNull() {
			ranges.MaxStorage = plan.ConfigRanges.MaxStorage.ValueInt64Pointer()
		}
		if !plan.ConfigRanges.MinCores.IsNull() {
			ranges.MinCores = plan.ConfigRanges.MinCores.ValueInt64Pointer()
		}
		if !plan.ConfigRanges.MaxCores.IsNull() {
			ranges.MaxCores = plan.ConfigRanges.MaxCores.ValueInt64Pointer()
		}
		if !plan.ConfigRanges.MinCoresPerSocket.IsNull() {
			ranges.MinCoresPerSocket = plan.ConfigRanges.MinCoresPerSocket.ValueInt64Pointer()
		}
		if !plan.ConfigRanges.MaxCoresPerSocket.IsNull() {
			ranges.MaxCoresPerSocket = plan.ConfigRanges.MaxCoresPerSocket.ValueInt64Pointer()
		}
		if !plan.ConfigRanges.MinPerDiskSize.IsNull() {
			ranges.MinPerDiskSize = plan.ConfigRanges.MinPerDiskSize.ValueInt64Pointer()
		}
		if !plan.ConfigRanges.MaxPerDiskSize.IsNull() {
			ranges.MaxPerDiskSize = plan.ConfigRanges.MaxPerDiskSize.ValueInt64Pointer()
		}
		if !plan.ConfigRanges.MinSockets.IsNull() {
			ranges.MinSockets = plan.ConfigRanges.MinSockets.ValueInt64Pointer()
		}
		if !plan.ConfigRanges.MaxSockets.IsNull() {
			ranges.MaxSockets = plan.ConfigRanges.MaxSockets.ValueInt64Pointer()
		}

		config.Ranges = ranges
	}
	addServicePlan.Config = config

	return nil
}

// memoryRangesFor returns the configured memory ranges as they are to be
// sent — nil for one that is not configured — looking the appliance's
// handling up only when one is.
func memoryRangesFor(ctx context.Context, client *sdk.APIClient, plan *ServicePlanModel) (*int64, *int64, error) {
	minSet := !plan.ConfigRanges.MinMemory.IsNull() && !plan.ConfigRanges.MinMemory.IsUnknown()
	maxSet := !plan.ConfigRanges.MaxMemory.IsNull() && !plan.ConfigRanges.MaxMemory.IsUnknown()
	if !minSet && !maxSet {
		return nil, nil, nil
	}

	unit := "mb"
	if !plan.MemorySizeType.IsNull() && !plan.MemorySizeType.IsUnknown() && plan.MemorySizeType.ValueString() != "" {
		unit = plan.MemorySizeType.ValueString()
	}

	divisor, err := memoryRangeDivisor(ctx, client, unit)
	if err != nil {
		return nil, nil, err
	}

	var minMemory, maxMemory *int64
	if minSet {
		v, err := memoryRangeToSend("min_memory", plan.ConfigRanges.MinMemory.ValueInt64(), divisor, unit)
		if err != nil {
			return nil, nil, err
		}
		minMemory = &v
	}
	if maxSet {
		v, err := memoryRangeToSend("max_memory", plan.ConfigRanges.MaxMemory.ValueInt64(), divisor, unit)
		if err != nil {
			return nil, nil, err
		}
		maxMemory = &v
	}

	return minMemory, maxMemory, nil
}

// configuredMemoryRanges returns the configured memory ranges in bytes, by
// attribute name, for the check against what the appliance stored.
func configuredMemoryRanges(plan *ServicePlanModel) map[string]*int64 {
	out := map[string]*int64{}
	if plan.ConfigRanges.IsNull() || plan.ConfigRanges.IsUnknown() {
		return out
	}

	if !plan.ConfigRanges.MinMemory.IsNull() && !plan.ConfigRanges.MinMemory.IsUnknown() {
		out["min_memory"] = plan.ConfigRanges.MinMemory.ValueInt64Pointer()
	}
	if !plan.ConfigRanges.MaxMemory.IsNull() && !plan.ConfigRanges.MaxMemory.IsUnknown() {
		out["max_memory"] = plan.ConfigRanges.MaxMemory.ValueInt64Pointer()
	}

	return out
}

// storedMemoryRanges returns the memory ranges read back, by attribute name.
func storedMemoryRanges(state *ServicePlanModel) map[string]*int64 {
	out := map[string]*int64{}
	if state.ConfigRanges.IsNull() || state.ConfigRanges.IsUnknown() {
		return out
	}

	if !state.ConfigRanges.MinMemory.IsNull() {
		out["min_memory"] = state.ConfigRanges.MinMemory.ValueInt64Pointer()
	}
	if !state.ConfigRanges.MaxMemory.IsNull() {
		out["max_memory"] = state.ConfigRanges.MaxMemory.ValueInt64Pointer()
	}

	return out
}

// helper function to nest schema values into config struct for updates. The
// memory ranges are sent as the appliance expects them; see memory_ranges.go.
func setConfigInUpdate(
	ctx context.Context,
	client *sdk.APIClient,
	plan *ServicePlanModel,
	updateServicePlan *sdk.UpdateServicePlansRequestServicePlan,
) error {
	config := &sdk.UpdateServicePlansRequestServicePlanConfig{}

	// top level config fields
	if !plan.StorageSizeType.IsNull() && !plan.StorageSizeType.IsUnknown() {
		config.StorageSizeType = plan.StorageSizeType.ValueStringPointer()
	}
	if !plan.MemorySizeType.IsNull() && !plan.MemorySizeType.IsUnknown() {
		config.MemorySizeType = plan.MemorySizeType.ValueStringPointer()
	}

	// ConfigRanges
	if !plan.ConfigRanges.IsNull() {
		ranges := sdk.UpdateServicePlansRequestServicePlanConfigRanges{}

		minMemory, maxMemory, err := memoryRangesFor(ctx, client, plan)
		if err != nil {
			return err
		}
		ranges.MinMemory = minMemory
		ranges.MaxMemory = maxMemory

		if !plan.ConfigRanges.MinStorage.IsNull() {
			ranges.MinStorage = plan.ConfigRanges.MinStorage.ValueInt64Pointer()
		}
		if !plan.ConfigRanges.MaxStorage.IsNull() {
			ranges.MaxStorage = plan.ConfigRanges.MaxStorage.ValueInt64Pointer()
		}
		if !plan.ConfigRanges.MinCores.IsNull() {
			ranges.MinCores = plan.ConfigRanges.MinCores.ValueInt64Pointer()
		}
		if !plan.ConfigRanges.MaxCores.IsNull() {
			ranges.MaxCores = plan.ConfigRanges.MaxCores.ValueInt64Pointer()
		}
		if !plan.ConfigRanges.MinCoresPerSocket.IsNull() {
			ranges.MinCoresPerSocket = plan.ConfigRanges.MinCoresPerSocket.ValueInt64Pointer()
		}
		if !plan.ConfigRanges.MaxCoresPerSocket.IsNull() {
			ranges.MaxCoresPerSocket = plan.ConfigRanges.MaxCoresPerSocket.ValueInt64Pointer()
		}
		if !plan.ConfigRanges.MinPerDiskSize.IsNull() {
			ranges.MinPerDiskSize = plan.ConfigRanges.MinPerDiskSize.ValueInt64Pointer()
		}
		if !plan.ConfigRanges.MaxPerDiskSize.IsNull() {
			ranges.MaxPerDiskSize = plan.ConfigRanges.MaxPerDiskSize.ValueInt64Pointer()
		}
		if !plan.ConfigRanges.MinSockets.IsNull() {
			ranges.MinSockets = plan.ConfigRanges.MinSockets.ValueInt64Pointer()
		}
		if !plan.ConfigRanges.MaxSockets.IsNull() {
			ranges.MaxSockets = plan.ConfigRanges.MaxSockets.ValueInt64Pointer()
		}
		config.Ranges = &ranges
	}

	updateServicePlan.Config = config

	return nil
}

func (r *Resource) Create(
	ctx context.Context,
	req resource.CreateRequest,
	resp *resource.CreateResponse,
) {
	var plan ServicePlanModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := plan.Name.ValueString()
	addServicePlan := &sdk.AddServicePlansRequestServicePlan{}

	client, err := r.NewClient(ctx)
	if err != nil {
		resp.Diagnostics.AddError(
			"create service plan resource",
			"service plan "+name+": failed to create client: "+err.Error(),
		)

		return
	}

	// required
	addServicePlan.Name = name
	addServicePlan.Code = plan.Code.ValueString()
	addServicePlan.MaxMemory = plan.MaxMemory.ValueInt64()
	addServicePlan.MaxStorage = plan.MaxStorage.ValueInt64()

	err = setProvisionTypeInCreate(ctx, client, &plan, addServicePlan)
	if err != nil {
		resp.Diagnostics.AddError(
			"create service plan resource",
			"set provision type ID from code failed : "+err.Error(),
		)

		return
	}

	// optional
	if !plan.PriceSetIds.IsNull() && !plan.PriceSetIds.IsUnknown() {
		var priceSetIDs []int64
		diags := plan.PriceSetIds.ElementsAs(ctx, &priceSetIDs, false)
		if diags.HasError() {
			resp.Diagnostics.Append(diags...)

			return
		}

		var pricesets []sdk.AddServicePlansRequestServicePlanPriceSetsInner
		for _, v := range priceSetIDs {
			priceset := sdk.AddServicePlansRequestServicePlanPriceSetsInner{
				Id: &v,
			}
			pricesets = append(pricesets, priceset)
		}

		addServicePlan.PriceSets = pricesets
	}

	setOptionalScalarsInCreate(&plan, addServicePlan)

	if err := setConfigInCreate(ctx, client, &plan, addServicePlan); err != nil {
		resp.Diagnostics.AddError("create service plan resource", "service plan "+name+": "+err.Error())

		return
	}

	perms, pdiags := permissionsForCreate(ctx, plan)
	resp.Diagnostics.Append(pdiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	addServicePlan.Permissions = perms

	addServicePlanRequest := &sdk.AddServicePlansRequest{ServicePlan: *addServicePlan}

	servicePlan, hresp, err := client.ServicePlansAPI.AddServicePlans(
		ctx,
	).AddServicePlansRequest(*addServicePlanRequest).Execute()
	if err != nil || hresp.StatusCode != http.StatusOK {
		resp.Diagnostics.AddError(
			"create service plan resource",
			"service plan "+name+" POST failed: "+errfmt.ErrMsg(err, hresp),
		)

		return
	}

	if servicePlan.Id == nil {
		resp.Diagnostics.AddError(
			"create service plan resource",
			"service plan"+name+" id is nil",
		)

		return
	}
	id := *servicePlan.Id
	plan.Id = types.Int64Value(id)

	// Helper to taint the resource state on an error after the POST request
	taintResourceState := func(id int64) {
		cleanup.TaintResourceState(ctx, cleanup.TaintResourceStateConfig{
			ResourceType: "service_plan",
			ResourceID:   id,
			StateWriter:  &resp.State,
			Diagnostics:  &resp.Diagnostics,
		})
	}

	state, found, diags := getServicePlanAsState(ctx, id, client, plan.ConfigRanges)
	if !found && !diags.HasError() {
		diags.AddError("failed to read service plan state", fmt.Sprintf("Service plan %d was created but could not be read", id))
	}
	if diags.HasError() {
		resp.Diagnostics.Append(diags...)
		resp.Diagnostics.AddError(
			"failed to read service plan state",
			fmt.Sprintf("Service plan %d was created but could not be read", id),
		)
		taintResourceState(id)

		return
	}

	if err := memoryRangesAsStored(configuredMemoryRanges(&plan), storedMemoryRanges(&state)); err != nil {
		resp.Diagnostics.AddError("create service plan resource", fmt.Sprintf("service plan %d was created but %s", id, err.Error()))
		taintResourceState(id)

		return
	}

	state.TenantIds = keepEmptyShape(ctx, plan.TenantIds, state.TenantIds)

	resp.Diagnostics.Append(clearable.Record(ctx, req.Config, resp.Private, clearableAttributes)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		resp.Diagnostics.AddError(
			"failed to set service plan state",
			fmt.Sprintf("Service plan %d was created but state could not be saved", id),
		)
		taintResourceState(id)

		return
	}
}

func (r *Resource) Update(
	ctx context.Context,
	req resource.UpdateRequest,
	resp *resource.UpdateResponse,
) {
	var plan, state ServicePlanModel

	// Get prior state (has the ID) before touching any Value* methods.
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.Id.ValueInt64()

	servicePlan := &sdk.UpdateServicePlansRequestServicePlan{}
	// Set all updateable fields from plan
	if !plan.Name.IsNull() && !plan.Name.IsUnknown() {
		servicePlan.Name = plan.Name.ValueStringPointer()
	}

	if !plan.Code.IsNull() && !plan.Code.IsUnknown() {
		servicePlan.Code = plan.Code.ValueStringPointer()
	}

	// Attributes removed from the configuration since the last apply, to be
	// cleared. Read before Record, below, overwrites what it reads.
	pending, pdiags := clearable.Compute(ctx, req.Config, req.State, req.Private, clearableAttributes)
	resp.Diagnostics.Append(pdiags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Sent when known, null when being cleared, not sent otherwise.
	clearable.NullableString(pending, "description", plan.Description, &servicePlan.Description)

	if !plan.MaxStorage.IsNull() && !plan.MaxStorage.IsUnknown() {
		servicePlan.MaxStorage = plan.MaxStorage.ValueInt64Pointer()
	}

	if !plan.MaxMemory.IsNull() && !plan.MaxMemory.IsUnknown() {
		servicePlan.MaxMemory = plan.MaxMemory.ValueInt64Pointer()
	}

	if !plan.MaxCores.IsNull() && !plan.MaxCores.IsUnknown() {
		servicePlan.MaxCores = plan.MaxCores.ValueInt64Pointer()
	}

	// Sent when known, null when being cleared (no disk count limit), not
	// sent otherwise.
	clearable.NullableInt64(pending, "max_disks", plan.MaxDisks, &servicePlan.MaxDisks)

	if !plan.CoresPerSocket.IsNull() && !plan.CoresPerSocket.IsUnknown() {
		servicePlan.CoresPerSocket = plan.CoresPerSocket.ValueInt64Pointer()
	}

	if !plan.MaxCpu.IsNull() && !plan.MaxCpu.IsUnknown() {
		servicePlan.MaxCpu = plan.MaxCpu.ValueInt64Pointer()
	}

	if !plan.CustomCpu.IsNull() && !plan.CustomCpu.IsUnknown() {
		servicePlan.CustomCpu = plan.CustomCpu.ValueBoolPointer()
	}

	if !plan.CustomCores.IsNull() && !plan.CustomCores.IsUnknown() {
		servicePlan.CustomCores = plan.CustomCores.ValueBoolPointer()
	}

	if !plan.CustomMaxStorage.IsNull() && !plan.CustomMaxStorage.IsUnknown() {
		servicePlan.CustomMaxStorage = plan.CustomMaxStorage.ValueBoolPointer()
	}

	if !plan.CustomMaxMemory.IsNull() && !plan.CustomMaxMemory.IsUnknown() {
		servicePlan.CustomMaxMemory = plan.CustomMaxMemory.ValueBoolPointer()
	}

	if !plan.AddVolumes.IsNull() && !plan.AddVolumes.IsUnknown() {
		servicePlan.AddVolumes = plan.AddVolumes.ValueBoolPointer()
	}

	if !plan.SortOrder.IsNull() && !plan.SortOrder.IsUnknown() {
		servicePlan.SortOrder = plan.SortOrder.ValueInt64Pointer()
	}

	if !plan.Visibility.IsNull() && !plan.Visibility.IsUnknown() {
		servicePlan.Visibility = plan.Visibility.ValueStringPointer()
	}

	// Sent when known, null when being cleared, not sent otherwise.
	clearable.NullableString(pending, "region_code", plan.RegionCode, &servicePlan.RegionCode)

	if !plan.MaxGpus.IsNull() && !plan.MaxGpus.IsUnknown() {
		servicePlan.MaxGpus = plan.MaxGpus.ValueInt64Pointer()
	}

	if !plan.CustomMaxDataStorage.IsNull() && !plan.CustomMaxDataStorage.IsUnknown() {
		servicePlan.CustomMaxDataStorage = plan.CustomMaxDataStorage.ValueBoolPointer()
	}

	// The planned price sets when known; an empty list — every price set
	// removed — when the attribute is being cleared.
	priceSetIDs, sendPriceSets, psdiags := pending.Int64s(ctx, "price_set_ids", plan.PriceSetIds)
	resp.Diagnostics.Append(psdiags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if sendPriceSets {
		updatePricesets := make([]sdk.UpdateServicePlansRequestServicePlanPriceSetsInner, 0, len(priceSetIDs))
		for _, psid := range priceSetIDs {
			updatePricesets = append(updatePricesets, sdk.UpdateServicePlansRequestServicePlanPriceSetsInner{Id: &psid})
		}
		servicePlan.PriceSets = updatePricesets
	}

	client, err := r.NewClient(ctx)
	if err != nil {
		resp.Diagnostics.AddError(
			"update service plan resource",
			"failed to create client: "+err.Error(),
		)

		return
	}

	// The tenants and the group permissions; see permissions.go.
	perms, permdiags := permissionsForUpdate(ctx, plan, pending, currentGroupPermissions(client, id))
	resp.Diagnostics.Append(permdiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	servicePlan.Permissions = perms

	if err := setConfigInUpdate(ctx, client, &plan, servicePlan); err != nil {
		resp.Diagnostics.AddError("update service plan resource", fmt.Sprintf("service plan %d: %s", id, err.Error()))

		return
	}

	// Handle provision type if specified - must be done before creating the request
	if !plan.ProvisionTypeCode.IsNull() && !plan.ProvisionTypeCode.IsUnknown() {
		err := setProvisionTypeInUpdate(ctx, client, &plan, servicePlan)
		if err != nil {
			resp.Diagnostics.AddError(
				"update service plan resource",
				"set provision type ID from code failed: "+err.Error(),
			)

			return
		}
	}

	updateServicePlanReq := &sdk.UpdateServicePlansRequest{ServicePlan: *servicePlan}

	_, hresp, err := client.ServicePlansAPI.UpdateServicePlans(ctx, id).
		UpdateServicePlansRequest(*updateServicePlanReq).Execute()
	if err != nil || hresp.StatusCode != http.StatusOK {
		resp.Diagnostics.AddError(
			"update service plan resource",
			fmt.Sprintf("service plan %d UPDATE failed: %s",
				id, errfmt.ErrMsg(err, hresp)),
		)

		return
	}

	updatedState, found, diags := getServicePlanAsState(ctx, id, client, plan.ConfigRanges)
	if !found && !diags.HasError() {
		diags.AddError("update service plan resource", fmt.Sprintf("service plan %d not found after update", id))
	}
	if diags.HasError() {
		resp.Diagnostics.Append(diags...)
		resp.Diagnostics.AddError(
			"update service plan resource",
			fmt.Sprintf("service plan %d: failed to read from api", id),
		)

		return
	}

	if err := memoryRangesAsStored(configuredMemoryRanges(&plan), storedMemoryRanges(&updatedState)); err != nil {
		resp.Diagnostics.AddError("update service plan resource", fmt.Sprintf("service plan %d: %s", id, err.Error()))

		return
	}

	updatedState.TenantIds = keepEmptyShape(ctx, plan.TenantIds, updatedState.TenantIds)

	resp.Diagnostics.Append(clearable.Record(ctx, req.Config, resp.Private, clearableAttributes)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &updatedState)...)
}

func (r *Resource) Read(
	ctx context.Context,
	req resource.ReadRequest,
	resp *resource.ReadResponse,
) {
	var plan ServicePlanModel

	diags := req.State.Get(ctx, &plan)
	if diags.HasError() {
		return
	}

	client, err := r.NewClient(ctx)
	if err != nil {
		resp.Diagnostics.AddError(
			"read service plan resource",
			"new client call failed with "+err.Error(),
		)

		return
	}

	id := plan.Id.ValueInt64()
	state, found, diags := getServicePlanAsState(ctx, id, client, plan.ConfigRanges)
	if diags.HasError() {
		resp.Diagnostics.Append(diags...)

		return
	}

	// The service plan was deleted out of band (Morpheus returned 404); remove
	// it from state so the next plan recreates it instead of erroring.
	if !found {
		tflog.Info(ctx, fmt.Sprintf("service plan %d not found, removing from state", id))
		resp.State.RemoveResource(ctx)

		return
	}

	state.TenantIds = keepEmptyShape(ctx, plan.TenantIds, state.TenantIds)

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Fill any schema-declared default the API omitted (null in state) so an
	// imported resource does not plan a change nobody made. MORPH-16192.
	resp.Diagnostics.Append(
		schemadefaults.Apply(ctx, ServicePlanResourceSchema(ctx), &resp.State)...,
	)
}

func (r *Resource) Delete(
	ctx context.Context,
	req resource.DeleteRequest,
	resp *resource.DeleteResponse,
) {
	var data ServicePlanModel

	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)

	if resp.Diagnostics.HasError() {
		return
	}

	id := data.Id.ValueInt64()

	client, _ := r.NewClient(ctx)

	result, hresp, err := client.ServicePlansAPI.RemoveServicePlans(ctx, id).Execute()
	if err := errfmt.CheckDeleted(result, err, hresp); err != nil {
		resp.Diagnostics.AddError(
			"delete service plan resource",
			fmt.Sprintf("service plan %d: DELETE failed ", id)+err.Error(),
		)

		return
	}
}

func (r *Resource) ImportState(
	ctx context.Context,
	req resource.ImportStateRequest,
	resp *resource.ImportStateResponse,
) {
	id, err := strconv.Atoi(req.ID)
	if err != nil {
		resp.Diagnostics.AddError(
			"import service plan resource",
			"provided import ID '"+req.ID+"' is invalid (non-number)",
		)

		return
	}

	diags := resp.State.SetAttribute(
		ctx, path.Root("id"), id,
	)
	resp.Diagnostics.Append(diags...)
}

// This method is called by Terraform's ValidateResourceConfig RPC.
// we use this to validate min and max ranges set by boolean values in the schema.
// If the boolean value is null or false, then setting the corresponding min/max range is redundant.
func (r *Resource) ValidateConfig(
	ctx context.Context,
	req resource.ValidateConfigRequest,
	resp *resource.ValidateConfigResponse,
) {
	var config ServicePlanModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)

	if resp.Diagnostics.HasError() {
		return
	}

	if !config.ConfigRanges.IsNull() {

		// Only validate if the boolean value is explicitly false (not null/unknown)
		if !config.CustomMaxMemory.IsNull() && !config.CustomMaxMemory.IsUnknown() && !config.CustomMaxMemory.ValueBool() {

			if !config.ConfigRanges.MinMemory.IsNull() {
				resp.Diagnostics.AddAttributeError(
					path.Root("config_ranges.min_memory"),
					"Conflicting attributes in configuration",
					"min_memory set when custom_memory has not been\n"+
						"set to true.\n"+
						"Set custom_memory to true to add a min_memory value.",
				)

				return
			}
			if !config.ConfigRanges.MaxMemory.IsNull() {
				resp.Diagnostics.AddAttributeError(
					path.Root("config_ranges.max_memory"),
					"Conflicting attributes in configuration",
					"max_memory set when custom_memory has not been\n"+
						"set to true.\n"+
						"Set custom_memory to true to add a max_memory value.",
				)

				return
			}
		}

		if !config.CustomMaxStorage.IsNull() && !config.CustomMaxStorage.IsUnknown() && !config.CustomMaxStorage.ValueBool() {

			if !config.ConfigRanges.MinStorage.IsNull() {
				resp.Diagnostics.AddAttributeError(
					path.Root("config_ranges.min_storage"),
					"Conflicting attributes in configuration",
					"min_storage set when custom_storage has not been\n"+
						"set to true.\n"+
						"Set custom_storage to true to add a min_storage value.",
				)

				return
			}
			if !config.ConfigRanges.MaxStorage.IsNull() {
				resp.Diagnostics.AddAttributeError(
					path.Root("config_ranges.max_storage"),
					"Conflicting attributes in configuration",
					"max_storage set when custom_storage has not been\n"+
						"set to true.\n"+
						"Set custom_storage to true to add a max_storage value.",
				)

				return
			}
		}

		// customCores is used with minCores and maxCores
		// if customCores is false or null, then min max should not be specified
		if !config.CustomCores.IsNull() && !config.CustomCores.IsUnknown() && !config.CustomCores.ValueBool() {

			if !config.ConfigRanges.MinCores.IsNull() {
				resp.Diagnostics.AddAttributeError(
					path.Root("config_ranges.min_cores"),
					"Conflicting attributes in configuration",
					"min_cores set when custom_cores has not been\n"+
						"set to true.\n"+
						"Set custom_cores to true to add a min_cores value.",
				)

				return
			}
			if !config.ConfigRanges.MaxCores.IsNull() {
				resp.Diagnostics.AddAttributeError(
					path.Root("config_ranges.max_cores"),
					"Conflicting attributes in configuration",
					"max_cores set when custom_cores has not been\n"+
						"set to true.\n"+
						"Set custom_cores to true to add a max_cores value.",
				)

				return
			}
		}

		if !config.AddVolumes.IsNull() && !config.AddVolumes.IsUnknown() && !config.AddVolumes.ValueBool() {

			if !config.ConfigRanges.MinPerDiskSize.IsNull() {
				resp.Diagnostics.AddAttributeError(
					path.Root("config.min_per_disk_size"),
					"Conflicting attributes in configuration",
					"min_per_disk_size set when add_volumes has not\n"+
						"been set to true.\n"+
						"Set add_volumes to true to add a min_per_disk_size value.",
				)

				return
			}
			if !config.ConfigRanges.MaxPerDiskSize.IsNull() {
				resp.Diagnostics.AddAttributeError(
					path.Root("config.max_per_disk_size"),
					"Conflicting attributes in configuration",
					"max_per_disk_size set when add_volumes has not\n"+
						"been set to true.\n"+
						"Set add_volumes to true to add a max_per_disk_size value.",
				)

				return
			}
		}
	}
}

// allNull reports whether every value of an attribute map is null.
func allNull(values map[string]attr.Value) bool {
	for _, v := range values {
		if !v.IsNull() {
			return false
		}
	}

	return true
}
