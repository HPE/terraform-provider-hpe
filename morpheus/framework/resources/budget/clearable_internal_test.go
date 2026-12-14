// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package budget

import (
	"context"
	"strings"
	"testing"

	"github.com/HPE/terraform-provider-hpe/morpheus/utils/clearable"
)

// Every optional attribute is either clearable or excluded with a reason; a
// new one fails this test until it is classified.
func TestUnitClearableClassificationIsComplete(t *testing.T) {
	t.Parallel()

	problems := clearable.Check(BudgetResourceSchema(context.Background()).Attributes, clearableAttributes, notClearable)
	if len(problems) != 0 {
		t.Fatalf("clearable classification:\n  %s", strings.Join(problems, "\n  "))
	}
}

// The forecast model is the one clearable attribute that is Optional and
// Computed, so removing it can only be told from a value the configuration
// never set by the record Create and Update write and ModifyPlan reads. This
// test names the attributes that depend on that wiring, so adding another
// is a deliberate change here.
func TestUnitClearableAttributesThatNeedTheRecord(t *testing.T) {
	t.Parallel()

	names := clearable.Computed(BudgetResourceSchema(context.Background()).Attributes, clearableAttributes)
	if strings.Join(names, ", ") != "forecast_type_id" {
		t.Fatalf("clearable attributes that need the record = [%s], want [forecast_type_id]", strings.Join(names, ", "))
	}
}

// The update that records an adopted budget's configuration needs an
// attribute no configuration can set; without one, a configuration that sets
// every marker would leave a later removal on the appliance.
func TestUnitAdoptionMarkerIsAlwaysAvailable(t *testing.T) {
	t.Parallel()

	if !clearable.MarkerAlwaysAvailable(BudgetResourceSchema(context.Background()).Attributes, adoptionMarkers...) {
		t.Fatalf("none of the adoption markers %v is read-only, so a configuration can set them all", adoptionMarkers)
	}
}
