// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package budget

import "github.com/HPE/terraform-provider-hpe/morpheus/utils/clearable"

// clearableAttributes are the optional attributes a user can remove from the
// configuration to clear on the budget. The description is Optional-only, so
// the plan carries the null and Update sends it. The forecast model is
// Optional+Computed, so ModifyPlan plans the clear once an apply has recorded
// it as configured; that record is what keeps a model the configuration never
// set, on a budget that was imported or is managed from before the attribute
// existed.
var clearableAttributes = clearable.Attributes{
	{Name: "description", Mode: clearable.Clear},
	{Name: "forecast_type_id", Mode: clearable.Clear},
}

// notClearable records why each remaining optional attribute is not cleared
// when it is removed from the configuration.
var notClearable = clearable.NotClearable{
	"associated_resource_id": "the resource the budget is scoped to; the current scope is kept when it is removed",
	"costs":                  "the amounts; the current amounts are kept when they are removed (set zeros to clear them)",
	"enabled":                "has a default; Terraform plans the default when it is removed",
	"end_date":               "defines the budget period, which is required: removing it without setting year is refused at plan time",
	"interval":               "has a default; Terraform plans the default when it is removed",
	"scope":                  "has a default; Terraform plans the default when it is removed",
	"start_date":             "defines the budget period, which is required: removing it without setting year is refused at plan time",
	"year":                   "defines the budget period, which is required: removing it without setting the dates is refused at plan time",
}
