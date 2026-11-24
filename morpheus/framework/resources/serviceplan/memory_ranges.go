// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package serviceplan

import (
	"context"
	"fmt"
	"strings"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/versioncheck"
)

// config_ranges.min_memory and max_memory are in bytes: that is how Morpheus
// stores them and compares them with an instance's memory, and how the
// resource has always taken them.
//
// From Morpheus 9.1 the API treats the memory ranges of a request as being
// in the request's memorySizeType — MB or GB, the unit the UI shows them in
// — and multiplies them into bytes before storing them (the UI sends MB or
// GB figures; before 9.1 it stored them as sent, which was the bug). A
// request of byte values therefore stores bytes × 1 MiB. The resource keeps
// its byte values and, on an appliance that converts, sends them divided by
// the unit, which the appliance multiplies back; what it reads back is bytes
// on every version. MORPH-21130.

// memoryRangeNormalizedFrom is the first appliance version that converts
// the memory ranges of a request into bytes.
const memoryRangeNormalizedFrom = ">= 9.1.0"

const (
	oneMiB int64 = 1 << 20
	oneGiB int64 = 1 << 30
)

// memoryRangeDivisor is what the configured byte values are divided by
// before they are sent: the memory size type's bytes on an appliance that
// converts them back, 1 on one that stores them as sent.
func memoryRangeDivisor(ctx context.Context, client *sdk.APIClient, memorySizeType string) (int64, error) {
	normalizes, err := versioncheck.AtLeast(ctx, client, memoryRangeNormalizedFrom)
	if err != nil {
		return 0, fmt.Errorf("could not tell how the appliance stores memory ranges: %w", err)
	}

	if !normalizes {
		return 1, nil
	}

	if strings.EqualFold(memorySizeType, "gb") {
		return oneGiB, nil
	}

	return oneMiB, nil
}

// memoryRangeToSend returns the value to send for a configured memory range
// in bytes. On an appliance that converts, the value must be a whole number
// of the unit, since that is what it stores.
func memoryRangeToSend(name string, bytes, divisor int64, memorySizeType string) (int64, error) {
	if divisor == 1 {
		return bytes, nil
	}

	if bytes%divisor != 0 {
		return 0, fmt.Errorf("config_ranges.%s = %d bytes is not a whole number of %s: Morpheus 9.1 and later store a "+
			"plan's memory ranges in whole units of memory_size_type (%d bytes each); use a multiple, or change "+
			"memory_size_type", name, bytes, strings.ToUpper(memorySizeType), divisor)
	}

	return bytes / divisor, nil
}

// memoryRangesAsStored checks the memory ranges the appliance stored
// against the configured bytes, so a version that handles them in a way
// the resource does not know fails with a plain message rather than
// Terraform's "inconsistent result" one.
func memoryRangesAsStored(configured, stored map[string]*int64) error {
	for name, want := range configured {
		if want == nil {
			continue
		}

		got := stored[name]
		if got == nil || *got != *want {
			gotText := "nothing"
			if got != nil {
				gotText = fmt.Sprintf("%d", *got)
			}

			return fmt.Errorf("the appliance stored config_ranges.%s as %s where %d bytes were configured; "+
				"this version's handling of memory ranges is not one the provider knows", name, gotText, *want)
		}
	}

	return nil
}
