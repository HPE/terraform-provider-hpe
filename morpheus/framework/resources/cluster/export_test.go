// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster

import (
	"testing"
	"time"
)

// SetHKSWorkerTimingForTest shortens the HKS worker waits for a test and
// restores them when it ends.
func SetHKSWorkerTimingForTest(t testing.TB, poll, removeRetryAfter time.Duration, removeAttempts int) {
	t.Helper()

	oldPoll, oldRetryAfter, oldAttempts := hksWorkerPollInterval, hksWorkerRemoveRetryAfter, hksWorkerRemoveAttempts
	hksWorkerPollInterval, hksWorkerRemoveRetryAfter, hksWorkerRemoveAttempts = poll, removeRetryAfter, removeAttempts
	t.Cleanup(func() {
		hksWorkerPollInterval, hksWorkerRemoveRetryAfter, hksWorkerRemoveAttempts = oldPoll, oldRetryAfter, oldAttempts
	})
}
