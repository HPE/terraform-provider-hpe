// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package serviceplan

import "github.com/HPE/terraform-provider-hpe/morpheus/utils/clearable"

// clearableAttributes are the optional attributes a user can remove from the
// configuration to clear on the service plan: the description and the disk
// count limit (sent as null) and the price sets (sent as an empty list).
// price_set_ids, max_disks, region_code and tenant_ids are Optional+Computed,
// so ModifyPlan plans the clear once an apply has recorded them as
// configured; description is Optional-only and needs no record.
//
// The record is what keeps a value the configuration never set: a region the
// plan already had when it was imported, or from before the attribute
// existed, is left alone rather than planned away.
//
// A cleared max_disks is sent as null, never as 0: Morpheus stores a literal
// 0 as a limit that rejects every instance on the plan (MORPH-18341), while
// null is "no limit", the same as a plan created without one.
var clearableAttributes = clearable.Attributes{
	{Name: "description", Mode: clearable.Clear},
	{Name: "max_disks", Mode: clearable.Clear},
	{Name: "price_set_ids", Mode: clearable.Clear},
	// The region code is sent as null; the tenants as an empty list (the
	// owning tenant keeps access).
	{Name: "region_code", Mode: clearable.Clear},
	{Name: "tenant_ids", Mode: clearable.Clear},
}

// notClearable records why each remaining optional attribute is not cleared
// when it is removed from the configuration.
var notClearable = clearable.NotClearable{
	"add_volumes":             "boolean",
	"custom_cores":            "boolean",
	"custom_cpu":              "boolean",
	"custom_max_memory":       "boolean",
	"custom_max_storage":      "boolean",
	"memory_size_type":        "has a default; Terraform plans the default when it is removed",
	"storage_size_type":       "has a default; Terraform plans the default when it is removed",
	"config_ranges":           "nested block; removing a whole block is not yet supported",
	"id":                      "the plan's identifier, configured only to adopt an existing plan",
	"max_cores":               "a plan limit Morpheus keeps a value for; the current value is kept when it is removed",
	"max_cpu":                 "a plan limit Morpheus keeps a value for; the current value is kept when it is removed",
	"max_gpus":                "a plan limit Morpheus keeps a value for; the current value is kept when it is removed",
	"sort_order":              "Morpheus assigns an order; the current value is kept when it is removed",
	"visibility":              "Morpheus keeps a value for it; the current value is kept when it is removed",
	"editable":                "set on create only; the current value is kept when it is removed",
	"custom_max_data_storage": "boolean",
	"resource_permissions":    "nested block; removing it keeps the current groups — set all = true to offer the plan in every group",
}
