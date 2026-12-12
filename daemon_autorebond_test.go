package main

// Tests for the automatic stale-bond recovery gating logic
// (daemon_autorebond.go). removeDeviceDBus is stubbed, following the same
// function-variable pattern as adbRun/stubADB, so these tests never touch a
// real D-Bus connection.

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// stubRemoveDevice replaces removeDeviceDBus for the duration of the test
// and returns a pointer to how many times it was called.
func stubRemoveDevice(t *testing.T, err error) *int {
	t.Helper()
	calls := new(int)
	prev := removeDeviceDBus
	removeDeviceDBus = func(_ *daemon, _ dbus.ObjectPath) error {
		*calls++
		return err
	}
	t.Cleanup(func() { removeDeviceDBus = prev })
	return calls
}

// storm seeds a linkObserver with stormWindow short-lived connect/disconnect
// cycles so observability().storm reports true, exactly like the field
// evidence of an unstable re-pair loop.
func storm(t *testing.T) *linkObserver {
	t.Helper()
	obs := &linkObserver{}
	now := time.Now()
	for i := 0; i < stormWindow; i++ {
		obs.noteConnected(now)
		now = now.Add(500 * time.Millisecond) // well under stormShortLink
		obs.noteDisconnected(now)
	}
	return obs
}

func TestMaybeAutoRecoverStaleBondSkipsWithoutOptIn(t *testing.T) {
	calls := stubRemoveDevice(t, nil)
	d := &daemon{obs: storm(t), bonded: true, adbTarget: "10.23.4.5:5555", autoRebond: false}
	d.maybeAutoRecoverStaleBond(time.Now())
	if *calls != 0 {
		t.Fatal("must not remove the bond when AutoRebond is not opted in")
	}
}

func TestMaybeAutoRecoverStaleBondSkipsWithoutADBTarget(t *testing.T) {
	calls := stubRemoveDevice(t, nil)
	d := &daemon{obs: storm(t), bonded: true, adbTarget: "", autoRebond: true}
	d.maybeAutoRecoverStaleBond(time.Now())
	if *calls != 0 {
		t.Fatal("must not remove the bond without an ADB target to auto-read the new PIN")
	}
}

func TestMaybeAutoRecoverStaleBondSkipsWithoutStorm(t *testing.T) {
	calls := stubRemoveDevice(t, nil)
	d := &daemon{obs: &linkObserver{}, bonded: true, adbTarget: "10.23.4.5:5555", autoRebond: true}
	d.maybeAutoRecoverStaleBond(time.Now())
	if *calls != 0 {
		t.Fatal("must not remove the bond without the storm signal: a single bad link is not evidence")
	}
}

func TestMaybeAutoRecoverStaleBondSkipsWithoutExistingBond(t *testing.T) {
	calls := stubRemoveDevice(t, nil)
	d := &daemon{obs: storm(t), bonded: false, adbTarget: "10.23.4.5:5555", autoRebond: true}
	d.maybeAutoRecoverStaleBond(time.Now())
	if *calls != 0 {
		t.Fatal("must not remove anything when there is no bond: normal commissioning already covers this case")
	}
}

func TestMaybeAutoRecoverStaleBondSkipsDuringAnOpenWindow(t *testing.T) {
	calls := stubRemoveDevice(t, nil)
	d := &daemon{obs: storm(t), bonded: true, adbTarget: "10.23.4.5:5555", autoRebond: true, commissioning: true}
	d.maybeAutoRecoverStaleBond(time.Now())
	if *calls != 0 {
		t.Fatal("must never interrupt an already-open commissioning window")
	}
}

func TestMaybeAutoRecoverStaleBondRespectsBackoff(t *testing.T) {
	calls := stubRemoveDevice(t, nil)
	now := time.Now()
	d := &daemon{obs: storm(t), bonded: true, adbTarget: "10.23.4.5:5555", autoRebond: true,
		lastAutoRecoveryAt: now.Add(-time.Minute)}
	d.maybeAutoRecoverStaleBond(now)
	if *calls != 0 {
		t.Fatal("must respect autoRecoveryBackoff: a projector that is simply unreachable must not be hammered")
	}
}

// TestMaybeAutoRecoverStaleBondRemovesTheBondAndStartsFreshCommission
// exercises the whole gating + removal + fresh-commission chain with
// startFreshADBCommission stubbed (StartCommission's own D-Bus success path
// is never unit-tested anywhere in this package — every existing commission
// test stays in the refusal branch, because a real Export call needs a live
// connection). The full remove -> fresh commission -> auto-read-PIN chain
// was verified against the real projector in the field on 2026-11-29
// (docs/field-notes.md §9.2/§9.3).
func TestMaybeAutoRecoverStaleBondRemovesTheBondAndStartsFreshCommission(t *testing.T) {
	removeCalls := stubRemoveDevice(t, nil)
	prevStart := startFreshADBCommission
	startCalls := 0
	startFreshADBCommission = func(_ *daemon) *apiError {
		startCalls++
		return nil
	}
	t.Cleanup(func() { startFreshADBCommission = prevStart })

	now := time.Now()
	obs := storm(t)
	d := &daemon{obs: obs, bonded: true, adbTarget: "10.23.4.5:5555", autoRebond: true,
		lastAutoRecoveryAt: now.Add(-autoRecoveryBackoff - time.Second)}
	d.maybeAutoRecoverStaleBond(now)

	if *removeCalls != 1 {
		t.Fatalf("removeBond calls = %d, want exactly 1", *removeCalls)
	}
	if startCalls != 1 {
		t.Fatalf("startFreshADBCommission calls = %d, want exactly 1", startCalls)
	}
	if d.lastAutoRecoveryAt != now {
		t.Fatal("lastAutoRecoveryAt must be stamped so the backoff actually applies to the next tick")
	}
	if obs.observability(now).storm {
		t.Fatal("the storm history must be cleared before the fresh commission window opens")
	}
}

// TestMaybeAutoRecoverStaleBondActsOnPeerRebondSuspectedBeforeFullStorm
// exercises the faster signal added after the 2026-12-12 field incident: two
// SMP Pairing Request/Failed round trips within rebondWindow (the exact
// signature confirmed in a real HCI capture, docs/field-notes.md §10.2) must
// trigger recovery even when the slower storm detector (which needs
// stormWindow completed short-lived disconnect cycles) has not fired yet.
func TestMaybeAutoRecoverStaleBondActsOnPeerRebondSuspectedBeforeFullStorm(t *testing.T) {
	removeCalls := stubRemoveDevice(t, nil)
	commissionCalls := stubFreshCommission(t)
	now := time.Now()
	obs := &linkObserver{}
	obs.noteSMP(0x01, now)
	obs.noteSMP(0x05, now)
	obs.noteSMP(0x01, now.Add(time.Second))
	obs.noteSMP(0x05, now.Add(time.Second))
	obs.noteSMP(0x01, now.Add(2*time.Second))
	obs.noteSMP(0x05, now.Add(2*time.Second))
	obs.noteSMP(0x01, now.Add(3*time.Second))
	obs.noteSMP(0x05, now.Add(3*time.Second))
	if obs.observability(now.Add(3 * time.Second)).storm {
		t.Fatal("test setup must not accidentally also satisfy the storm detector")
	}
	d := &daemon{obs: obs, bonded: true, adbTarget: "10.23.4.5:5555", autoRebond: true,
		report: &arrowReport{}}
	d.maybeAutoRecoverStaleBond(now.Add(3 * time.Second))
	if *removeCalls != 1 {
		t.Fatalf("removeBond calls = %d, want 1: peer_rebond_suspected must act without waiting for a full storm", *removeCalls)
	}
	if *commissionCalls != 1 {
		t.Fatalf("commission calls = %d, want 1", *commissionCalls)
	}
}

// TestMaybeAutoRecoverStaleBondIgnoresSingleSMPRoundTrip ensures one Pairing
// Request/Failed exchange alone is still not enough evidence for an
// automatic, irreversible bond removal — the action threshold is
// deliberately higher than GET /state's informational recentSMP>=2.
func TestMaybeAutoRecoverStaleBondIgnoresSingleSMPRoundTrip(t *testing.T) {
	calls := stubRemoveDevice(t, nil)
	now := time.Now()
	obs := &linkObserver{}
	obs.noteSMP(0x01, now)
	obs.noteSMP(0x05, now)
	d := &daemon{obs: obs, bonded: true, adbTarget: "10.23.4.5:5555", autoRebond: true,
		report: &arrowReport{}}
	d.maybeAutoRecoverStaleBond(now)
	if *calls != 0 {
		t.Fatal("a single SMP round trip is not evidence of a rebond loop")
	}
}

// TestMaybeAutoRecoverStaleBondIgnoresSMPAfterSubscription: once subscribed,
// earlier retries are stale evidence (same rule noteSubscribed already
// documents for the storm path).
func TestMaybeAutoRecoverStaleBondIgnoresSMPAfterSubscription(t *testing.T) {
	calls := stubRemoveDevice(t, nil)
	now := time.Now()
	obs := &linkObserver{}
	obs.noteSMP(0x01, now)
	obs.noteSMP(0x05, now)
	obs.noteSMP(0x01, now.Add(time.Second))
	obs.noteSMP(0x05, now.Add(time.Second))
	obs.noteSMP(0x01, now.Add(2*time.Second))
	obs.noteSMP(0x05, now.Add(2*time.Second))
	obs.noteSMP(0x01, now.Add(3*time.Second))
	obs.noteSMP(0x05, now.Add(3*time.Second))
	report := &arrowReport{}
	report.subscribed.Store(true)
	d := &daemon{obs: obs, bonded: true, adbTarget: "10.23.4.5:5555", autoRebond: true, report: report}
	d.maybeAutoRecoverStaleBond(now.Add(3 * time.Second))
	if *calls != 0 {
		t.Fatal("must not act on stale SMP evidence once the peer is already subscribed")
	}
}

func TestMaybeAutoRecoverStaleBondLogsButDoesNotFailOnCommissionError(t *testing.T) {
	stubRemoveDevice(t, nil)
	prevStart := startFreshADBCommission
	startFreshADBCommission = func(_ *daemon) *apiError {
		return &apiError{Status: 500, Code: "commission_start_failed", Reason: "boom"}
	}
	t.Cleanup(func() { startFreshADBCommission = prevStart })

	now := time.Now()
	d := &daemon{obs: storm(t), bonded: true, adbTarget: "10.23.4.5:5555", autoRebond: true,
		lastAutoRecoveryAt: now.Add(-autoRecoveryBackoff - time.Second)}
	d.maybeAutoRecoverStaleBond(now) // must not panic even though the fresh window failed to open
}

func TestMaybeAutoRecoverStaleBondDoesNotRepairWhenRemoveFails(t *testing.T) {
	calls := stubRemoveDevice(t, fmt.Errorf("org.bluez.Error.Failed"))
	now := time.Now()
	d := &daemon{obs: storm(t), bonded: true, adbTarget: "10.23.4.5:5555", autoRebond: true,
		lastAutoRecoveryAt: now.Add(-autoRecoveryBackoff - time.Second)}
	d.maybeAutoRecoverStaleBond(now)
	if *calls != 1 {
		t.Fatalf("removeBond calls = %d, want exactly 1", *calls)
	}
	if d.commissioning {
		t.Fatal("must not open a commission window when the bond removal itself failed")
	}
}

func stubADBAlive(t *testing.T, alive bool) {
	t.Helper()
	prev := adbAliveProbe
	adbAliveProbe = func(_ context.Context, _ string, _ time.Time) bool { return alive }
	t.Cleanup(func() { adbAliveProbe = prev })
}

func stubFreshCommission(t *testing.T) *int {
	t.Helper()
	calls := new(int)
	prev := startFreshADBCommission
	startFreshADBCommission = func(_ *daemon) *apiError {
		*calls++
		return nil
	}
	t.Cleanup(func() { startFreshADBCommission = prev })
	return calls
}

func TestMaybeAutoRecoverSilentLossStartsCommission(t *testing.T) {
	removeCalls := stubRemoveDevice(t, nil)
	commissionCalls := stubFreshCommission(t)
	stubADBAlive(t, true)
	now := time.Now()
	d := &daemon{
		obs:                     &linkObserver{},
		bonded:                  true,
		adbTarget:               "10.23.4.5:5555",
		autoRebond:              true,
		lastSubscribedAt:        now.Add(-time.Minute),
		silentRecoveryAttemptAt: now.Add(-2 * time.Minute),
		report:                  &arrowReport{},
	}
	d.maybeAutoRecoverSilent(now)
	if *removeCalls != 1 {
		t.Fatalf("removeBond calls = %d, want 1", *removeCalls)
	}
	if *commissionCalls != 1 {
		t.Fatalf("commission calls = %d, want 1", *commissionCalls)
	}
	// Backoff prevents a second attempt immediately.
	d.maybeAutoRecoverSilent(now.Add(time.Second))
	if *removeCalls != 1 || *commissionCalls != 1 {
		t.Fatalf("backoff failed: remove=%d commission=%d", *removeCalls, *commissionCalls)
	}
}

func TestMaybeAutoRecoverSilentLossIgnoresOldSubscription(t *testing.T) {
	removeCalls := stubRemoveDevice(t, nil)
	commissionCalls := stubFreshCommission(t)
	stubADBAlive(t, true)
	now := time.Now()
	d := &daemon{
		obs:                     &linkObserver{},
		bonded:                  true,
		adbTarget:               "10.23.4.5:5555",
		autoRebond:              true,
		lastSubscribedAt:        now.Add(-31 * time.Minute),
		silentRecoveryAttemptAt: now.Add(-2 * time.Minute),
		report:                  &arrowReport{},
	}
	d.maybeAutoRecoverSilent(now)
	if *removeCalls != 0 || *commissionCalls != 0 {
		t.Fatalf("must not re-pair an old peer: remove=%d commission=%d", *removeCalls, *commissionCalls)
	}
}

func TestMaybeAutoRecoverSilentLossSkipsWhenConnected(t *testing.T) {
	removeCalls := stubRemoveDevice(t, nil)
	commissionCalls := stubFreshCommission(t)
	stubADBAlive(t, true)
	now := time.Now()
	d := &daemon{
		obs:                     &linkObserver{},
		bonded:                  true,
		connected:               true,
		adbTarget:               "10.23.4.5:5555",
		autoRebond:              true,
		lastSubscribedAt:        now.Add(-time.Minute),
		silentRecoveryAttemptAt: now.Add(-2 * time.Minute),
		report:                  &arrowReport{},
	}
	d.maybeAutoRecoverSilent(now)
	if *removeCalls != 0 || *commissionCalls != 0 {
		t.Fatalf("must not re-pair an active link: remove=%d commission=%d", *removeCalls, *commissionCalls)
	}
}

func TestMaybeAutoRecoverSilentLossStartsCommissionWithoutBond(t *testing.T) {
	removeCalls := stubRemoveDevice(t, nil)
	commissionCalls := stubFreshCommission(t)
	stubADBAlive(t, true)
	now := time.Now()
	d := &daemon{
		obs:                     &linkObserver{},
		bonded:                  false,
		adbTarget:               "10.23.4.5:5555",
		autoRebond:              true,
		lastSubscribedAt:        now.Add(-time.Minute),
		silentRecoveryAttemptAt: now.Add(-2 * time.Minute),
		report:                  &arrowReport{},
	}
	d.maybeAutoRecoverSilent(now)
	if *removeCalls != 0 {
		t.Fatalf("must not remove a bond that does not exist: %d", *removeCalls)
	}
	if *commissionCalls != 1 {
		t.Fatalf("commission calls = %d, want 1", *commissionCalls)
	}
}

func TestMaybeAutoRecoverSilentSkipsWhenADBOffline(t *testing.T) {
	removeCalls := stubRemoveDevice(t, nil)
	commissionCalls := stubFreshCommission(t)
	prevProbe := adbAliveProbe
	adbAliveProbe = func(_ context.Context, _ string, _ time.Time) bool { return false }
	t.Cleanup(func() { adbAliveProbe = prevProbe })
	now := time.Now()
	d := &daemon{
		obs:                     &linkObserver{},
		bonded:                  true,
		adbTarget:               "10.23.4.5:5555",
		autoRebond:              true,
		lastSubscribedAt:        now.Add(-time.Minute),
		silentRecoveryAttemptAt: now.Add(-2 * time.Minute),
		report:                  &arrowReport{},
	}
	d.maybeAutoRecoverSilent(now)
	if *removeCalls != 0 || *commissionCalls != 0 {
		t.Fatalf("must not re-pair an offline projector: remove=%d commission=%d", *removeCalls, *commissionCalls)
	}
}
