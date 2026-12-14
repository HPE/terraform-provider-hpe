// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package serviceplan

import (
	"strings"
	"testing"
)

// On an appliance that converts memory ranges, a configured byte value is
// sent as a whole number of the unit; on one that stores them as sent, as
// is. MORPH-21130.
func TestUnitMemoryRangeToSend(t *testing.T) {
	t.Parallel()

	if v, err := memoryRangeToSend("min_memory", 2147483648, 1, "mb"); err != nil || v != 2147483648 {
		t.Errorf("as-sent appliance: %d, %v; want the bytes", v, err)
	}

	if v, err := memoryRangeToSend("min_memory", 2147483648, oneMiB, "mb"); err != nil || v != 2048 {
		t.Errorf("MB appliance: %d, %v; want 2048", v, err)
	}

	if v, err := memoryRangeToSend("max_memory", 4294967296, oneGiB, "gb"); err != nil || v != 4 {
		t.Errorf("GB appliance: %d, %v; want 4", v, err)
	}

	_, err := memoryRangeToSend("min_memory", 2097152, oneGiB, "gb")
	if err == nil || !strings.Contains(err.Error(), "config_ranges.min_memory = 2097152 bytes is not a whole number of GB") {
		t.Errorf("2 MiB on a GB appliance: %v; want the whole-unit error", err)
	}
}

// The read-back is held against the configuration, so a version that stores
// the ranges some other way is reported plainly.
func TestUnitMemoryRangesAsStored(t *testing.T) {
	t.Parallel()

	n := func(v int64) *int64 { return &v }

	same := map[string]*int64{"min_memory": n(1048576)}
	if err := memoryRangesAsStored(same, same); err != nil {
		t.Errorf("matching: %v", err)
	}

	if err := memoryRangesAsStored(map[string]*int64{}, map[string]*int64{"min_memory": n(5)}); err != nil {
		t.Errorf("nothing configured: %v", err)
	}

	err := memoryRangesAsStored(map[string]*int64{"max_memory": n(2097152)}, map[string]*int64{"max_memory": n(2199023255552)})
	if err == nil || !strings.Contains(err.Error(), "stored config_ranges.max_memory as 2199023255552 where 2097152 bytes were configured") {
		t.Errorf("multiplied: %v", err)
	}

	err = memoryRangesAsStored(map[string]*int64{"max_memory": n(2097152)}, map[string]*int64{})
	if err == nil || !strings.Contains(err.Error(), "as nothing") {
		t.Errorf("missing: %v", err)
	}
}
