// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package instances

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/utils/convert"
)

// objectValuer is satisfied by every generated nested value type, each of
// which knows how to render itself — null, unknown or known — as an object.
type objectValuer interface {
	ToObjectValue(ctx context.Context) (basetypes.ObjectValue, diag.Diagnostics)
}

// object renders a nested value as the object the element expects, collecting
// any diagnostics.
func object(ctx context.Context, v objectValuer, diags *diag.Diagnostics) basetypes.ObjectValue {
	obj, d := v.ToObjectValue(ctx)
	diags.Append(d...)

	return obj
}

// instanceToValue converts one API instance into the generated element type.
//
// The fields are mapped directly rather than re-decoded through the singular
// data source's type: the two endpoints describe the same instance but through
// differently named generated models. The element shape is kept in step with
// hpe_morpheus_instance by the spec — every element field is also a field of
// the singular, under the same name and nesting — so a configuration can read
// either interchangeably where they overlap.
func instanceToValue(
	ctx context.Context,
	inst *sdk.ListInstances200ResponseAllOfInstancesInner,
) (InstancesValue, diag.Diagnostics) {
	var diags diag.Diagnostics

	connectionInfo, d := convert.ToSetType(
		ctx,
		inst.ConnectionInfo,
		func(in sdk.ListInstances200ResponseAllOfInstancesInnerConnectionInfoInner) ConnectionInfoValue {
			return ConnectionInfoValue{
				Ip:    convert.StrToType(in.Ip),
				Name:  convert.StrToType(in.Name),
				Port:  convert.Int64ToType(in.Port.Get()),
				state: attr.ValueStateKnown,
			}
		},
	)
	diags.Append(d...)

	tags, d := convert.ToSetType(
		ctx,
		inst.Tags,
		func(in sdk.ListInstances200ResponseAllOfInstancesInnerTagsInner) TagsValue {
			return TagsValue{
				Name:  convert.StrToType(in.Name),
				Value: convert.StrToType(in.Value.Get()),
				state: attr.ValueStateKnown,
			}
		},
	)
	diags.Append(d...)

	v := InstancesValue{
		AutoScale:           convert.BoolToType(inst.AutoScale),
		Cloud:               object(ctx, cloudValue(inst.Cloud), &diags),
		Cluster:             object(ctx, clusterValue(ctx, inst.Cluster, &diags), &diags),
		ConfigGroup:         convert.StrToType(inst.ConfigGroup.Get()),
		ConfigId:            convert.StrToType(inst.ConfigId.Get()),
		ConfigRole:          convert.StrToType(inst.ConfigRole.Get()),
		ConnectionInfo:      connectionInfo,
		Containers:          convert.Int64SliceToSet(inst.Containers),
		CoresPerSocket:      convert.Int64ToType(inst.CoresPerSocket.Get()),
		CreatedBy:           object(ctx, createdByValue(inst.CreatedBy), &diags),
		CurrentDeployId:     convert.StrToType(inst.CurrentDeployId.Get()),
		DateCreated:         convert.TimeToType(inst.DateCreated),
		Description:         convert.StrToType(inst.Description.Get()),
		DisplayName:         convert.StrToType(inst.DisplayName),
		DomainName:          convert.StrToType(inst.DomainName.Get()),
		Environment:         convert.StrToType(inst.Environment.Get()),
		EnvironmentPrefix:   convert.StrToType(inst.EnvironmentPrefix.Get()),
		ErrorMessage:        convert.StrToType(inst.ErrorMessage.Get()),
		ExpireCount:         convert.Int64ToType(inst.ExpireCount),
		ExpireDays:          convert.Int64ToType(inst.ExpireDays),
		ExpireWarningSent:   convert.BoolToType(inst.ExpireWarningSent),
		FirewallEnabled:     convert.BoolToType(inst.FirewallEnabled),
		Group:               object(ctx, groupValue(inst.Group.Get()), &diags),
		HostName:            convert.StrToType(inst.HostName),
		HourlyCost:          convert.NumToType(inst.HourlyCost),
		HourlyPrice:         convert.NumToType(inst.HourlyPrice),
		Id:                  convert.Int64ToType(inst.Id),
		InstanceContext:     convert.StrToType(inst.InstanceContext.Get()),
		InstanceType:        object(ctx, instanceTypeValue(inst.InstanceType), &diags),
		InstanceVersion:     convert.StrToType(inst.InstanceVersion),
		IsBusy:              convert.BoolToType(inst.IsBusy),
		Labels:              convert.StrSliceToSet(inst.Labels),
		Layout:              object(ctx, layoutValue(inst.Layout), &diags),
		Locked:              convert.BoolToType(inst.Locked),
		MaxCores:            convert.Int64ToType(inst.MaxCores),
		MaxCpu:              convert.Int64ToType(inst.MaxCpu.Get()),
		MaxMemory:           convert.Int64ToType(inst.MaxMemory),
		MaxStorage:          convert.Int64ToType(inst.MaxStorage),
		Name:                convert.StrToType(inst.Name),
		NetworkLevel:        convert.StrToType(inst.NetworkLevel),
		Notes:               convert.StrToType(inst.Notes.Get()),
		Owner:               object(ctx, ownerValue(inst.Owner), &diags),
		Plan:                object(ctx, planValue(inst.Plan.Get()), &diags),
		RenewDays:           convert.Int64ToType(inst.RenewDays),
		Servers:             convert.Int64SliceToSet(inst.Servers),
		ShutdownCount:       convert.Int64ToType(inst.ShutdownCount),
		ShutdownDays:        convert.Int64ToType(inst.ShutdownDays),
		ShutdownRenewDays:   convert.Int64ToType(inst.ShutdownRenewDays),
		ShutdownWarningSent: convert.BoolToType(inst.ShutdownWarningSent),
		Status:              convert.StrToType(inst.Status),
		StatusEta:           convert.StrToType(inst.StatusEta.Get()),
		StatusMessage:       convert.StrToType(inst.StatusMessage.Get()),
		StatusPercent:       convert.StrToType(inst.StatusPercent.Get()),
		Tags:                tags,
		Tenant:              object(ctx, tenantValue(inst.Tenant.Get()), &diags),
		TenantId:            convert.Int64ToType(tenantID(inst)),
		UserStatus:          convert.StrToType(inst.UserStatus.Get()),
		Uuid:                convert.StrToType(inst.Uuid),
		state:               attr.ValueStateKnown,
	}

	return v, diags
}

func cloudValue(in *sdk.ListInstances200ResponseAllOfInstancesInnerCloud) CloudValue {
	if in == nil {
		return NewCloudValueNull()
	}

	return CloudValue{
		Id:        convert.Int64ToType(in.Id),
		Name:      convert.StrToType(in.Name),
		CloudType: convert.StrToType(in.Type),
		state:     attr.ValueStateKnown,
	}
}

func clusterValue(
	ctx context.Context,
	in *sdk.ListInstances200ResponseAllOfInstancesInnerCluster,
	diags *diag.Diagnostics,
) ClusterValue {
	if in == nil {
		return NewClusterValueNull()
	}

	clusterType := NewClusterTypeValueNull()
	if t := in.Type.Get(); t != nil {
		clusterType = ClusterTypeValue{
			Code:  convert.StrToType(t.Code),
			Id:    convert.Int64ToType(t.Id),
			Name:  convert.StrToType(t.Name),
			state: attr.ValueStateKnown,
		}
	}

	return ClusterValue{
		ClusterType: object(ctx, clusterType, diags),
		Id:          convert.Int64ToType(in.Id),
		Name:        convert.StrToType(in.Name),
		state:       attr.ValueStateKnown,
	}
}

func groupValue(in *sdk.ListInstances200ResponseAllOfInstancesInnerGroup) GroupValue {
	if in == nil {
		return NewGroupValueNull()
	}

	return GroupValue{
		Id:    convert.Int64ToType(in.Id),
		Name:  convert.StrToType(in.Name),
		state: attr.ValueStateKnown,
	}
}

func tenantValue(in *sdk.ListInstances200ResponseAllOfInstancesInnerTenant) TenantValue {
	if in == nil {
		return NewTenantValueNull()
	}

	return TenantValue{
		Id:    convert.Int64ToType(in.Id),
		Name:  convert.StrToType(in.Name),
		state: attr.ValueStateKnown,
	}
}

func planValue(in *sdk.ListInstances200ResponseAllOfInstancesInnerPlan) PlanValue {
	if in == nil {
		return NewPlanValueNull()
	}

	return PlanValue{
		Code:  convert.StrToType(in.Code),
		Id:    convert.Int64ToType(in.Id),
		Name:  convert.StrToType(in.Name),
		state: attr.ValueStateKnown,
	}
}

func layoutValue(in *sdk.ListInstances200ResponseAllOfInstancesInnerLayout) LayoutValue {
	if in == nil {
		return NewLayoutValueNull()
	}

	return LayoutValue{
		Id:                convert.Int64ToType(in.Id),
		Name:              convert.StrToType(in.Name),
		ProvisionTypeCode: convert.StrToType(in.ProvisionTypeCode),
		ProvisionTypeId:   convert.Int64ToType(in.ProvisionTypeId),
		state:             attr.ValueStateKnown,
	}
}

func instanceTypeValue(in *sdk.ListInstances200ResponseAllOfInstancesInnerInstanceType) InstanceTypeValue {
	if in == nil {
		return NewInstanceTypeValueNull()
	}

	return InstanceTypeValue{
		Category: convert.StrToType(in.Category),
		Code:     convert.StrToType(in.Code),
		Id:       convert.Int64ToType(in.Id),
		Image:    convert.StrToType(in.Image),
		Name:     convert.StrToType(in.Name),
		state:    attr.ValueStateKnown,
	}
}

func createdByValue(in *sdk.ListInstances200ResponseAllOfInstancesInnerCreatedBy) CreatedByValue {
	if in == nil {
		return NewCreatedByValueNull()
	}

	return CreatedByValue{
		Id:       convert.Int64ToType(in.Id),
		Username: convert.StrToType(in.Username),
		state:    attr.ValueStateKnown,
	}
}

func ownerValue(in *sdk.ListInstances200ResponseAllOfInstancesInnerOwner) OwnerValue {
	if in == nil {
		return NewOwnerValueNull()
	}

	return OwnerValue{
		Id:       convert.Int64ToType(in.Id),
		Username: convert.StrToType(in.Username),
		state:    attr.ValueStateKnown,
	}
}
