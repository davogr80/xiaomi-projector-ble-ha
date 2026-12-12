package main

// Automatic stale-bond recovery: the one deliberate, opt-in exception to
// this daemon's "never remove bonds" rule.
//
// Field evidence (docs/field-notes.md §9.2, 2026-11-29): when "Add Remote" is
// reopened against a peer that already has a bond, Android can enter an
// unstable re-pairing loop — several LINK CONNECTED -> SMP PAIRING_REQUEST ->
// DISCONNECTED cycles within seconds — and then simply give up reconnecting,
// leaving the mando unusable until a human runs `bluetoothctl remove` and
// re-pairs from scratch by hand. That manual step is exactly what this file
// automates: when the daemon's own existing reconnect-storm detector
// (observability().storm, already computed for the advertising veto) fires
// while a bond exists, remove the stale bond via BlueZ and open a fresh ADB
// commission window — the PIN is then read automatically by the native ADB
// client (daemon_adb.go), with no human needed at any step.

import (
	"context"
	"fmt"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	// autoRecoveryBackoff bounds how often one removal+re-pair attempt may
	// run. A projector that is simply off or unreachable must not drive a
	// tight remove/re-pair loop against a peer that can never answer.
	autoRecoveryBackoff = 5 * time.Minute
	// autoRecoveryWindow is the commission window opened for the automatic
	// re-pair. It must comfortably cover the native ADB passkey read, which
	// can itself wait up to 60s per attempt (see daemon_adb.go).
	autoRecoveryWindow = 90 * time.Second
	// silentLossTimeout is how long a bond that was recently subscribed may
	// stay unconnected/unsubscribed before the watchdog re-pairs. It must be
	// longer than a normal BLE reconnect but shorter than a user noticing.
	silentLossTimeout = 60 * time.Second
	// silentSubscriptionWindow bounds how recent a subscription must be for
	// the watchdog to trust that the projector was actually in use.
	silentSubscriptionWindow = 30 * time.Minute
)

// removeDeviceDBus is the real BlueZ call, overridden in tests so the gating
// logic in maybeAutoRecoverStaleBond can be exercised without a live D-Bus
// connection — the same function-variable pattern as adbRun/stubADB.
var removeDeviceDBus = func(d *daemon, peer dbus.ObjectPath) error {
	adapter := d.c.Object("org.bluez", "/org/bluez/hci0")
	return adapter.Call("org.bluez.Adapter1.RemoveDevice", 0, peer).Err
}

// removeBond unpairs and forgets the configured peer — the same operation
// `bluetoothctl remove <mac>` performs. It is the ONLY place in this
// codebase that ever does this; every other path is explicitly documented as
// never touching an existing bond.
func (d *daemon) removeBond() error {
	return removeDeviceDBus(d, d.peer)
}

// startFreshADBCommission is StartCommission's call site here, pulled behind
// a variable like removeDeviceDBus: StartCommission's success path needs a
// live D-Bus Export, which no test in this package can provide, so tests
// stub this indirection instead of the real method.
var startFreshADBCommission = func(d *daemon) *apiError {
	return d.StartCommission(pairingADB, autoRecoveryWindow)
}

// adbAliveProbe reports whether the projector answers a trivial ADB command.
// The silent-loss watchdog must not re-pair a projector that is simply off:
// a stale bond plus an offline ADB is an off projector, not a lost BLE link.
var adbAliveProbe = func(ctx context.Context, target string, deadline time.Time) bool {
	out, err := adbRun(ctx, min(adbCommandLimit, time.Until(deadline)), "-s", target, "shell", "true")
	refusal := adbConnectRefusal(out)
	clear(out)
	return err == nil && refusal == ""
}

// maybeAutoRecoverStaleBond runs from the 1 s supervisor, right alongside
// maybeStartAddRemote. It only acts when every one of these holds:
//   - the operator opted in (AutoRebond) and configured an ADB target (the
//     only route that can read the new PIN without a human);
//   - no commissioning window is already open (never interrupt one);
//   - a bond exists (nothing to remove otherwise — normal commissioning
//     already covers the unbonded case);
//   - the reconnect-storm detector just fired (several short-lived links in
//     a row), which is the daemon's own existing evidence that reconnecting
//     to the CURRENT bond is not working;
//   - the backoff since the last attempt has elapsed.
func (d *daemon) maybeAutoRecoverStaleBond(now time.Time) {
	obs := d.obs.observability(now)
	// peerRebondSuspected acts on the same SMP evidence GET /state already
	// surfaces (daemon_runtime.go), but at a higher bar: two FULL Pairing
	// Request/Failed round trips (4 raw events: request, failed, request,
	// failed) within rebondWindow, never reaching a subscription. Field
	// evidence from a real HCI capture (docs/field-notes.md §10.2,
	// 2026-12-12) confirms this exact signature IS the stale-peer-bond
	// failure: the Pi's own Security Request gets answered with a fresh
	// Pairing Request instead of re-encryption, and the Pi then rejects it
	// (Pairing Failed: Pairing Not Supported) because it still considers
	// the existing bond valid. Waiting for the storm detector's full
	// stormWindow of completed short-lived disconnect cycles to also fire
	// cost several extra minutes of the same loop in the field; acting on
	// this more specific signal recovers much faster. The bar is doubled
	// from GET /state's informational recentSMP>=2 (which is fine as a
	// single-request-glitch early warning for a human to read) precisely
	// because this path removes the bond automatically: one bad exchange
	// is not evidence of a repeating loop, exactly as the storm detector's
	// own "a single bad link is not evidence" rule already holds.
	const recentSMPActionThreshold = 4
	peerRebondSuspected := d.report != nil && !d.report.subscribed.Load() && obs.recentSMP >= recentSMPActionThreshold
	triggered := obs.storm || peerRebondSuspected
	d.mu.Lock()
	if !triggered || !d.autoRebond || d.adbTarget == "" || d.commissioning || !d.bonded ||
		now.Before(d.lastAutoRecoveryAt.Add(autoRecoveryBackoff)) {
		d.mu.Unlock()
		return
	}
	d.lastAutoRecoveryAt = now
	d.mu.Unlock()

	reason := "reconnect_storm"
	if !obs.storm {
		reason = "peer_rebond_suspected"
	}
	fmt.Printf("HOGPD_AUTO_RECOVERY_START reason=%s\n", reason)
	if err := d.removeBond(); err != nil {
		fmt.Printf("HOGPD_AUTO_RECOVERY_REMOVE_FAILED detail=%q\n", adbSanitize(err.Error()))
		return
	}
	fmt.Println("HOGPD_BOND_REMOVED")
	// The short-lived links that triggered the storm were evidence against
	// the OLD bond; they must not also veto advertising for the fresh
	// window about to open.
	d.obs.clearStorm()
	var apiErr *apiError
	for attempt := 0; attempt < 3; attempt++ {
		if apiErr = startFreshADBCommission(d); apiErr == nil {
			break
		}
		fmt.Printf("HOGPD_AUTO_RECOVERY_COMMISSION_RETRY attempt=%d detail=%q\n", attempt+1, apiErr.Reason)
		time.Sleep(3 * time.Second)
	}
	if apiErr != nil {
		fmt.Printf("HOGPD_AUTO_RECOVERY_COMMISSION_FAILED detail=%q\n", apiErr.Reason)
		return
	}
	fmt.Println("HOGPD_AUTO_RECOVERY_COMMISSION_STARTED")
}

// maybeAutoRecoverSilent handles the failure the storm detector cannot see:
// the bond is still present but the link never returns and nobody is
// subscribing. It only acts if the peer was subscribed recently, so a
// projector that has been off for hours is not re-commissioned. It reuses the
// same remove+commission path as the storm recovery, with its own 60 s grace.
func (d *daemon) maybeAutoRecoverSilent(now time.Time) {
	d.mu.Lock()
	if !d.autoRebond || d.adbTarget == "" || d.commissioning || d.bluezStale || d.quietActive(now) {
		d.mu.Unlock()
		return
	}
	if now.Before(d.lastAutoRecoveryAt.Add(autoRecoveryBackoff)) {
		d.mu.Unlock()
		return
	}
	if d.connected || d.report.subscribed.Load() {
		d.silentRecoveryAttemptAt = time.Time{}
		d.mu.Unlock()
		return
	}
	if d.lastSubscribedAt.IsZero() || now.Sub(d.lastSubscribedAt) > silentSubscriptionWindow {
		d.mu.Unlock()
		return
	}
	if d.silentRecoveryAttemptAt.IsZero() {
		d.silentRecoveryAttemptAt = now
		d.mu.Unlock()
		return
	}
	if now.Sub(d.silentRecoveryAttemptAt) < silentLossTimeout {
		d.mu.Unlock()
		return
	}
	d.lastAutoRecoveryAt = now
	d.silentRecoveryAttemptAt = time.Time{}
	d.mu.Unlock()

	fmt.Println("HOGPD_AUTO_RECOVERY_START reason=silent_loss")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	alive := adbAliveProbe(ctx, d.adbTarget, time.Now().Add(5*time.Second))
	cancel()
	if !alive {
		fmt.Println("HOGPD_AUTO_RECOVERY_SKIP reason=adb_offline")
		return
	}
	if d.bonded {
		if err := d.removeBond(); err != nil {
			fmt.Printf("HOGPD_AUTO_RECOVERY_REMOVE_FAILED detail=%q\n", adbSanitize(err.Error()))
			return
		}
		fmt.Println("HOGPD_BOND_REMOVED")
	}
	d.obs.clearStorm()
	var apiErr *apiError
	for attempt := 0; attempt < 3; attempt++ {
		if apiErr = startFreshADBCommission(d); apiErr == nil {
			break
		}
		fmt.Printf("HOGPD_AUTO_RECOVERY_COMMISSION_RETRY attempt=%d detail=%q\n", attempt+1, apiErr.Reason)
		time.Sleep(3 * time.Second)
	}
	if apiErr != nil {
		fmt.Printf("HOGPD_AUTO_RECOVERY_COMMISSION_FAILED detail=%q\n", apiErr.Reason)
		return
	}
	fmt.Println("HOGPD_AUTO_RECOVERY_COMMISSION_STARTED")
}
