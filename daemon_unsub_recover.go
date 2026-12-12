package main

// 0.4.9: after the projector reboots, Android keeps the bond but treats the
// HID as already connected (state 2) and never subscribes, so the Pi stays
// "connected, unsubscribed" forever (field-notes: reboot limit). The only
// thing proven to fix it is a fresh bond + ADB-read PIN. This watchdog does
// that automatically when the link has been up and unsubscribed for a while.
// Bounded by autoRecoveryBackoff; never runs while commissioning.

import (
	"fmt"
	"time"
)

const unsubRecoverAfter = 25 * time.Second

func unsubRecoverDecision(now, linkedSince, lastRecovery time.Time,
	autoRebond, hasADB, bonded, connected, subscribed, commissioning bool) bool {
	if !autoRebond || !hasADB || !bonded || !connected || subscribed || commissioning || linkedSince.IsZero() {
		return false
	}
	if now.Before(lastRecovery.Add(autoRecoveryBackoff)) {
		return false
	}
	return now.Sub(linkedSince) >= unsubRecoverAfter
}

func (d *daemon) maybeRecoverUnsubscribed(now time.Time) {
	subscribed := d.report.subscribed.Load()
	d.mu.Lock()
	if !d.connected || subscribed {
		d.unsubLinkedSince = time.Time{}
	} else if d.unsubLinkedSince.IsZero() {
		d.unsubLinkedSince = now
	}
	if !unsubRecoverDecision(now, d.unsubLinkedSince, d.lastAutoRecoveryAt, d.autoRebond,
		d.adbTarget != "", d.bonded, d.connected, subscribed, d.commissioning) {
		d.mu.Unlock()
		return
	}
	d.lastAutoRecoveryAt = now
	d.unsubLinkedSince = time.Time{}
	d.mu.Unlock()

	fmt.Println("HOGPD_AUTO_RECOVERY_START reason=connected_unsubscribed")
	if err := d.removeBond(); err != nil {
		fmt.Printf("HOGPD_AUTO_RECOVERY_REMOVE_FAILED detail=%q\n", adbSanitize(err.Error()))
		return
	}
	fmt.Println("HOGPD_BOND_REMOVED")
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
