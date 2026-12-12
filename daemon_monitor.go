package main

import (
	"fmt"
	"time"
)

// refresh reads BlueZ once, updates the cached view and the informational
// block reason. It never writes to BlueZ.
func (d *daemon) refresh() {
	bonded, connected, peers, err := d.peerFacts()
	ownerStale := d.bluezOwnerChanged()
	snap := d.obs.snapshot()

	now := time.Now()

	d.mu.Lock()
	prevBlocked, prevBonded, prevStale := d.blocked, d.bonded, d.bluezStale
	prevSubscribed := d.subscribedSeen
	subscribed := d.report.subscribed.Load()
	if ownerStale {
		d.bluezStale = true
	}
	// BlueZ retains the CCC in memory for bonded peers. Never synthesize a
	// subscription or reuse a generation: require a previously validated report,
	// the same BlueZ process, a single peer and a new encrypted connection.
	if err != nil || !bonded || !subscribed || !snap.monitorOK || d.bluezStale || len(peers) > 1 || (len(peers) == 1 && peers[0] != string(d.peer)) {
		d.resumeEligible = false
	}
	if d.resumeEligible && connected && len(peers) == 1 && snap.tracked && snap.encrypted && !d.commissioning && (!d.captured || d.captureGen != snap.generation) {
		d.armed, d.captured, d.captureGen, d.resumed = true, true, snap.generation, true
		fmt.Printf("HOGPD_CCC_RESUMED generation=%d\n", snap.generation)
	}
	if err != nil {
		d.blocked = blockBondUnavailable
		d.bonded = false
		d.connected = false
	} else {
		d.bonded, d.connected = bonded, connected
		switch {
		case d.bluezStale:
			d.blocked = blockBlueZRestart
		case !bonded:
			if d.commissioning {
				d.blocked = blockCommissioning
			} else {
				d.blocked = blockBondMissing
			}
		case !snap.monitorOK:
			d.blocked = blockMonitorDown
		case !snap.tracked:
			d.blocked = blockLinkNotTracked
		case !subscribed || !d.armed || !d.captured || (d.resumed && !snap.encrypted):
			d.blocked = blockNotSubscribed
		default:
			d.blocked = gateReason(gateState{
				Bonded:               bonded,
				Subscribed:           subscribed && d.armed,
				Captured:             d.captured,
				SubscribedGeneration: d.captureGen,
				Generation:           snap.generation,
				Tracked:              snap.tracked,
				MonitorOK:            snap.monitorOK,
				PeerPath:             string(d.peer),
				ConnectedPeers:       peers,
			})
		}
	}
	if d.blocked == "" && !d.resumed && connected {
		d.resumeEligible = true
	}
	if subscribed && !prevSubscribed {
		d.lastSubscribedAt = now
		d.silentRecoveryAttemptAt = time.Time{}
	}
	if !subscribed && prevSubscribed {
		d.silentRecoveryAttemptAt = time.Time{}
	}
	d.subscribedSeen = subscribed
	blocked, nowBonded, nowStale := d.blocked, d.bonded, d.bluezStale
	d.mu.Unlock()
	if !prevStale && nowStale {
		fmt.Println("HOGPD_BLUEZ_RESTARTED (sin recuperación automática; reiniciar el daemon)")
	}
	if err != nil {
		return
	}
	if prevBonded && !nowBonded {
		fmt.Println("HOGPD_BLOCKED reason=bond_missing (sin emparejar, sin borrar)")
	} else if prevBlocked != blocked && blocked != "" {
		fmt.Printf("HOGPD_BLOCKED reason=%s\n", blocked)
	} else if prevBlocked != "" && blocked == "" {
		fmt.Println("HOGPD_READY_FOR_KEYS")
	}
}

// bluezOwnerChanged compares the current org.bluez owner with the one captured
// at startup. Any change or read error is treated as a restart: fail closed.
func (d *daemon) bluezOwnerChanged() bool {
	d.mu.Lock()
	known := d.bluezOwner
	d.mu.Unlock()
	if known == "" {
		return false
	}
	cur, err := d.currentOwner()
	return err != nil || cur != known
}

// wantAdvertising is the single advertising policy: only when a bond exists,
// no link is tracked, the HCI monitor is healthy and BlueZ has not restarted.
// With a dead monitor the daemon must stop advertising instead of pretending
// to be operational. Two timers can also veto advertising without touching the
// link: the /quiet window (§7.10 S1) and the reconnect-storm backoff (§7.10 c).
func (d *daemon) wantAdvertising() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	snap := d.obs.snapshot()
	if d.quietActive(time.Now()) {
		return false
	}
	if d.obs.observability(time.Now()).storm {
		return false
	}
	if d.commissioning && !d.bluezStale && snap.monitorOK && !snap.tracked {
		// While commissioning, advertising is the only way the peer can find
		// the device. It never implies a bond exists yet.
		return true
	}
	return d.bonded && !d.bluezStale && snap.monitorOK && !snap.tracked
}

// monitor runs the 1 s supervisor: refresh state, keep advertising alive,
// capture the link generation of a fresh subscription, and drop that trust as
// soon as the generation moves.
func (d *daemon) monitor() {
	tick := time.NewTicker(1 * time.Second)
	defer tick.Stop()
	for range tick.C {
		d.refresh()
		d.commissionCheck()
		d.maybeStartAddRemote(time.Now())
		d.maybeAutoRecoverStaleBond(time.Now())
		d.maybeAutoRecoverSilent(time.Now())
		d.maybeRecoverUnsubscribed(time.Now())

		snap := d.obs.snapshot()
		d.mu.Lock()
		if !snap.monitorOK {
			d.armed, d.captured, d.captureGen = false, false, 0
			d.mu.Unlock()
			continue
		}
		armed, captured, capture, stale := advanceCapture(d.report.subscribed.Load(), d.armed, snap.tracked, d.captured, snap.generation, d.captureGen)
		d.armed, d.captured, d.captureGen = armed, captured, capture
		d.mu.Unlock()
		if stale {
			fmt.Println("HOGPD_SUBSCRIPTION_STALE")
		}
	}
}
