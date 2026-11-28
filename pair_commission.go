package main

// Portable commissioning core shared by the add-on daemon (--commission) and
// the alternative launcher (--mode pair). Only the half that needs no
// Bluetooth headers lives here: capability selection, the passkey wait budget,
// the single-consumer stdin feed and the bond-cycle decision. The D-Bus/HCI
// setup stays in hci_linux.go, so the launcher keeps its own GATT application,
// advertising instance and SSH lifecycle instead of importing the add-on.

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"
)

// pairAgentCapability is the Agent1 capability the alternative launcher
// registers for a pairing window. It is derived from the same table the daemon
// uses for --commission, so mode pair cannot drift back to KeyboardDisplay,
// where BlueZ may choose DisplayPasskey/confirmation instead of asking for the
// PIN. KeyboardOnly is the capability in the 2026-11-28 field log that reached
// RequestPasskey.
func pairAgentCapability() string {
	capability, _ := pairingCapability(pairingPasskey)
	return capability
}

// modePairsWithPin reports which launcher modes open a pairing window and must
// therefore use the daemon's passkey capability. Observation-only modes do not
// touch the pairing path.
func modePairsWithPin(mode string) bool {
	switch mode {
	case "pair", "pair-power", "pair-keys":
		return true
	default:
		return false
	}
}

// passkeyFeed is the alternative launcher's passkey delivery route: whole
// lines from one reader (os.Stdin across the SSH session), consumed by exactly
// one goroutine for the life of the process. A scanner per RequestPasskey
// would steal lines from a later attempt and leave a blocked goroutine behind
// after the first timeout.
type passkeyFeed struct {
	once  sync.Once
	lines chan string
	open  func()
}

func newPasskeyFeed(r io.Reader) *passkeyFeed {
	f := &passkeyFeed{lines: make(chan string, 1)}
	f.open = func() { go stdinReaderLoop(r, f.lines) }
	return f
}

func (f *passkeyFeed) read(timeout time.Duration, cancel <-chan struct{}) (uint32, error) {
	f.once.Do(func() {
		if f.open != nil {
			f.open()
		}
	})
	return readPasskeyLines(f.lines, timeout, cancel)
}

// pairBondObserved is the daemon's commissionOutcome reduced to the one fact
// the launcher reports: this window produced the bond. A bond that already
// existed when the window opened is not evidence of success, and
// commissionOutcome enforces that.
func pairBondObserved(pairSeen, bondedAtStart, bonded bool, until, now time.Time) bool {
	return commissionOutcome(true, pairSeen, bonded, bondedAtStart, until, now) == "bonded"
}

// pairWindowWithBond waits out the advertising window while sampling the bond
// state. It deliberately does not end the window early: the GATT application
// must stay registered after the bond so Android can read PnP and subscribe in
// the same process (the cycle validated on 2026-11-27). The only effect is one
// evidence line per window; bonds are never touched.
func pairWindowWithBond(ctx context.Context, until time.Time, bonds func() (bool, error), passkeySeen func() bool) {
	bondedAtStart, startKnown := false, false
	if bonded, err := bonds(); err == nil {
		bondedAtStart, startKnown = bonded, true
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	reported := false
	for {
		now := time.Now()
		if !reported && startKnown {
			if bonded, err := bonds(); err == nil &&
				pairBondObserved(passkeySeen(), bondedAtStart, bonded, until, now) {
				reported = true
				fmt.Println("PAIR_COMMISSION_BOND observed_bond=true")
			}
		}
		if !now.Before(until) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
