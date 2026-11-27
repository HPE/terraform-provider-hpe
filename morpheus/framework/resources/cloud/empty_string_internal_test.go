// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cloud

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

// emptyAsPlanned keeps a configured "" when Morpheus holds nothing for the
// attribute, and changes nothing else: an omitted attribute still reads null
// (import included, where there is no prior value), a value Morpheus does hold
// is returned whatever the plan says, so a change made on the appliance still
// shows as drift, and an unknown planned value is not taken for "".
// MORPH-21042.
func TestUnitEmptyAsPlanned(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		read, planned types.String
		want          types.String
	}{
		{
			name: "configured empty string, nothing on the appliance",
			read: types.StringNull(), planned: types.StringValue(""), want: types.StringValue(""),
		},
		{
			name: "attribute omitted, nothing on the appliance",
			read: types.StringNull(), planned: types.StringNull(), want: types.StringNull(),
		},
		{
			name: "planned value not known yet",
			read: types.StringNull(), planned: types.StringUnknown(), want: types.StringNull(),
		},
		{
			name: "a planned value the appliance did not keep is not papered over",
			read: types.StringNull(), planned: types.StringValue("https://x"), want: types.StringNull(),
		},
		{
			name: "the appliance holds a value over a prior empty string: drift shows",
			read: types.StringValue("https://x"), planned: types.StringValue(""), want: types.StringValue("https://x"),
		},
		{
			name: "the appliance holds a value over an omitted attribute",
			read: types.StringValue("https://x"), planned: types.StringNull(), want: types.StringValue("https://x"),
		},
		{
			name: "both empty strings",
			read: types.StringValue(""), planned: types.StringValue(""), want: types.StringValue(""),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := emptyAsPlanned(tc.read, tc.planned); !got.Equal(tc.want) {
				t.Errorf("emptyAsPlanned(%v, %v) = %v, want %v", tc.read, tc.planned, got, tc.want)
			}
		})
	}
}
