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

// SetHKSWorkerRemoveHoldForTest shortens the total time a removal waits on
// running removal processes before the retry fires anyway.
func SetHKSWorkerRemoveHoldForTest(t testing.TB, hold time.Duration) {
	t.Helper()

	old := hksWorkerRemoveHold
	hksWorkerRemoveHold = hold
	t.Cleanup(func() { hksWorkerRemoveHold = old })
}

// SetHVMHostTimingForTest shortens the HVM host polling for a test and
// restores it when the test ends.
func SetHVMHostTimingForTest(t testing.TB, poll time.Duration) {
	t.Helper()

	old := hvmHostPollInterval
	hvmHostPollInterval = poll
	t.Cleanup(func() { hvmHostPollInterval = old })
}

// SetHVMSDNTimingForTest shortens the SDN onboarding wait and the
// offboarding quiet period for a test and restores them when it ends.
func SetHVMSDNTimingForTest(t testing.TB, onboardTimeout, offboardGrace time.Duration) {
	t.Helper()

	oldTimeout, oldGrace := hvmSDNOnboardTimeout, hvmSDNOffboardGrace
	hvmSDNOnboardTimeout, hvmSDNOffboardGrace = onboardTimeout, offboardGrace
	t.Cleanup(func() { hvmSDNOnboardTimeout, hvmSDNOffboardGrace = oldTimeout, oldGrace })
}

// SetHVMEvacuateTimingForTest shortens the wait for maintenance mode to
// empty a host and restores it when the test ends.
func SetHVMEvacuateTimingForTest(t testing.TB, timeout time.Duration) {
	t.Helper()

	old := hvmHostEvacuateTimeout
	hvmHostEvacuateTimeout = timeout
	t.Cleanup(func() { hvmHostEvacuateTimeout = old })
}

// SetHVMPostProvisionTimingForTest shortens the post-provision wait and the
// grace for a host that shows no post-provision process.
func SetHVMPostProvisionTimingForTest(t testing.TB, timeout, grace time.Duration) {
	t.Helper()

	oldTimeout, oldGrace := hvmPostProvisionTimeout, hvmPostProvisionGrace
	hvmPostProvisionTimeout, hvmPostProvisionGrace = timeout, grace
	t.Cleanup(func() { hvmPostProvisionTimeout, hvmPostProvisionGrace = oldTimeout, oldGrace })
}
