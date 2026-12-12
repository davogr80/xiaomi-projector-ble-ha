package main

// Experimental (0.4.5): after an unprompted reconnect to an existing bond,
// Android (MiProjLAS2) never starts HOGP discovery and never writes the CCCD:
// BleRemoteControllerService logs "don't connect, hogp connection state is:2"
// and bta_gattc cannot allocate a client. The link looks "already connected"
// to it. Dropping the link once from our side lets the next reconnect start
// from state 0. Bounded: at most kickMax drops, then a long pause. Never
// while commissioning, never removes the bond.

import (
	"fmt"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	kickAfter = 8 * time.Second  // linked and unsubscribed for this long
	kickMax   = 3                // drops before pausing
	kickGap   = 20 * time.Second // minimum spacing between drops
	kickPause = 10 * time.Minute // pause after kickMax drops
)

var disconnectDeviceDBus = func(d *daemon, peer dbus.ObjectPath) error {
	return d.c.Object("org.bluez", peer).Call("org.bluez.Device1.Disconnect", 0).Err
}

// kickDecision is pure so it can be tested without D-Bus.
func kickDecision(now, linkedSince, lastKick, pausedUntil time.Time, kicks int,
	bonded, connected, subscribed, commissioning bool) bool {
	if !bonded || !connected || subscribed || commissioning || linkedSince.IsZero() {
		return false
	}
	if now.Before(pausedUntil) || now.Sub(linkedSince) < kickAfter {
		return false
	}
	return kicks < kickMax && now.Sub(lastKick) >= kickGap
}

func (d *daemon) maybeKickUnsubscribed(now time.Time) {
	subscribed := d.report.subscribed.Load()
	d.mu.Lock()
	if !d.connected {
		d.kickLinkedSince = time.Time{}
	} else if d.kickLinkedSince.IsZero() {
		d.kickLinkedSince = now
	}
	if subscribed {
		d.kickCount = 0
	}
	if !kickDecision(now, d.kickLinkedSince, d.kickLastAt, d.kickPausedUntil, d.kickCount,
		d.bonded, d.connected, subscribed, d.commissioning) {
		d.mu.Unlock()
		return
	}
	d.kickCount++
	d.kickLastAt = now
	n := d.kickCount
	if n >= kickMax {
		d.kickPausedUntil = now.Add(kickPause)
		d.kickCount = 0
	}
	d.kickLinkedSince = time.Time{}
	d.mu.Unlock()
	if err := disconnectDeviceDBus(d, d.peer); err != nil {
		fmt.Printf("HOGPD_KICK_FAILED n=%d detail=%q\n", n, adbSanitize(err.Error()))
		return
	}
	fmt.Printf("HOGPD_KICK n=%d reason=not_subscribed\n", n)
}
