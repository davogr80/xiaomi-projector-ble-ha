package main

import (
	"errors"
	"testing"
)

// TestAddAdvertisingRetriesOnceAfterStuckInstance covers the 2026-12-12
// field incident (docs/field-notes.md §10.1): the controller returned
// "cannot allocate memory" (MGMT_STATUS_NO_RESOURCES) from Add Advertising
// while the projector was retrying PAIRING_REQUEST, leaving the daemon
// unable to re-advertise and the bond's subscription stale. addAdvertising
// must retry exactly once — dropping whatever instance the controller still
// holds in between — before giving up, and must not retry a second time.
func TestAddAdvertisingRetriesOnceAfterStuckInstance(t *testing.T) {
	d := newTestDaemon(t, &linkObserver{})
	// A fake positive fd short-circuits d.mgmt() past the real MGMT socket
	// (see hogpd.go: "if d.mgmtFD > 0 { return d.mgmtFD, nil }"), so the
	// test never touches a live Bluetooth controller.
	d.mgmtFD = 99999

	attempts := 0
	d.addAdvertisingAttempt = func() error {
		attempts++
		if attempts == 1 {
			return errors.New("cannot allocate memory")
		}
		return nil
	}
	_ = d.addAdvertising() // the post-retry scan-response write still fails
	// under the non-Linux HCI stub; only the retry count is under test here.
	if attempts != 2 {
		t.Fatalf("addAdvertisingAttempt called %d times, want exactly 2 (one retry after the stuck instance)", attempts)
	}
}

// TestAddAdvertisingGivesUpAfterOneRetry ensures a controller that is
// genuinely out of resources (not just one stale instance) does not get
// retried forever — exactly one retry, then the original-shaped failure
// propagates so the caller's HOGPD_ADVERTISING_FAILED log still fires.
func TestAddAdvertisingGivesUpAfterOneRetry(t *testing.T) {
	d := newTestDaemon(t, &linkObserver{})
	d.mgmtFD = 99999

	attempts := 0
	d.addAdvertisingAttempt = func() error {
		attempts++
		return errors.New("cannot allocate memory")
	}
	if err := d.addAdvertising(); err == nil {
		t.Fatal("addAdvertising returned nil error, want the persistent ENOMEM to propagate")
	}
	if attempts != 2 {
		t.Fatalf("addAdvertisingAttempt called %d times, want exactly 2 (initial + one retry, no more)", attempts)
	}
}
