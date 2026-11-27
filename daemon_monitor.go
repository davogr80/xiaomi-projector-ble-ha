package main

import (
	"fmt"
	"time"
)

// refresh reads BlueZ once, updates the cached view and the informational
// block reason. It never writes to BlueZ.
func (d *daemon) refresh() {
	bonded, connected, peers, err := readPeerFacts(d.c, d.peer)
	snap := d.obs.snapshot()
	subscribed := d.report.subscribed.Load()

	d.mu.Lock()
	defer d.mu.Unlock()
	prevBlocked, prevBonded := d.blocked, d.bonded
	if err != nil {
		d.blocked = blockBondUnavailable
		d.bonded = false
		d.connected = false
	} else {
		d.bonded, d.connected = bonded, connected
		switch {
		case !bonded:
			d.blocked = blockBondMissing
		case !snap.monitorOK:
			d.blocked = blockMonitorDown
		case !snap.tracked:
			d.blocked = blockLinkNotTracked
		case !subscribed || !d.armed || d.captureGen == 0:
			d.blocked = blockNotSubscribed
		default:
			d.blocked = gateReason(gateState{
				Bonded:               bonded,
				Subscribed:           subscribed && d.armed,
				SubscribedGeneration: d.captureGen,
				Generation:           snap.generation,
				Tracked:              snap.tracked,
				MonitorOK:            snap.monitorOK,
				PeerPath:             string(d.peer),
				ConnectedPeers:       peers,
			})
		}
	}
	blocked, nowBonded := d.blocked, d.bonded
	d.mu.Unlock()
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
	d.setAdvertising(bonded && !snap.tracked)
}

// monitor runs the 1 s supervisor: refresh state, keep advertising alive,
// capture the link generation of a fresh subscription, and drop that trust as
// soon as the generation moves.
func (d *daemon) monitor() {
	tick := time.NewTicker(1 * time.Second)
	defer tick.Stop()
	for range tick.C {
		d.refresh()

		snap := d.obs.snapshot()
		d.mu.Lock()
		armed, capture, stale := advanceCapture(d.report.subscribed.Load(), d.armed, snap.tracked, snap.generation, d.captureGen)
		d.armed, d.captureGen = armed, capture
		d.mu.Unlock()
		if stale {
			fmt.Println("HOGPD_SUBSCRIPTION_STALE")
		}
	}
}
