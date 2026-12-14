// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package serviceplan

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

	problems := clearable.Check(ServicePlanResourceSchema(context.Background()).Attributes, clearableAttributes, notClearable)
	if len(problems) != 0 {
		t.Fatalf("clearable classification:\n  %s", strings.Join(problems, "\n  "))
	}
}

// The update that records an adopted plan's configuration needs an attribute
// no configuration can set; without one, a configuration that sets every
// marker would leave later removals on the appliance.
func TestUnitAdoptionMarkerIsAlwaysAvailable(t *testing.T) {
	t.Parallel()

	if !clearable.MarkerAlwaysAvailable(ServicePlanResourceSchema(context.Background()).Attributes, adoptionMarkers...) {
		t.Fatalf("none of the adoption markers %v is read-only, so a configuration can set them all", adoptionMarkers)
	}
}
