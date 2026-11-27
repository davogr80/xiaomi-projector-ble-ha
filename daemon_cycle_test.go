package main

import (
	"testing"
)

// readyPreexistingLink wires a daemon in the state reached when the bond and the
// HCI link already existed at startup and Android has subscribed.
func readyPreexistingLink(t *testing.T) (*daemon, *linkObserver) {
	t.Helper()
	obs := &linkObserver{}
	obs.handle = 0x0040
	obs.tracked = true
	obs.generation.Store(1)
	d := newTestDaemon(t, obs)
	d.report.subscribed.Store(true)
	armed, captured, capture, _ := advanceCapture(true, true, true, false, 1, 0)
	d.armed, d.captured, d.captureGen = armed, captured, capture
	d.bonded = true
	d.connected = true
	d.bluezOwner = "old-owner"
	owner := "old-owner"
	d.owner = func() (string, error) { return owner, nil }
	d.refresh()
	return d, obs
}

func TestBlueZRestartBlocksWithoutPretending(t *testing.T) {
	d, _ := readyPreexistingLink(t)
	if got := d.Status().Blocked; got != "" {
		t.Fatalf("estado inicial bloqueado: %q", got)
	}
	if !d.wantAdvertising() {
		// A tracked link means "do not advertise"; this assertion is only to
		// make the policy explicit below.
		t.Log("enlace activo: no se anuncia")
	}
	if _, apiErr := d.SendKey("right"); apiErr != nil {
		t.Fatalf("SendKey inicial=%v", apiErr)
	}

	// bluetoothd restarts: same D-Bus name, different owner.
	d.owner = func() (string, error) { return "new-owner", nil }
	d.refresh()
	st := d.Status()
	if st.Blocked != blockBlueZRestart {
		t.Fatalf("blocked=%q, quiero %q", st.Blocked, blockBlueZRestart)
	}
	if d.wantAdvertising() {
		t.Fatal("tras reinicio de BlueZ no debe anunciarse")
	}
	if _, apiErr := d.SendKey("up"); apiErr == nil || apiErr.Status != 503 || apiErr.Reason != blockBlueZRestart {
		t.Fatalf("SendKey tras reinicio=%v", apiErr)
	}
}

func TestBlueZOwnerReadErrorBlocks(t *testing.T) {
	d, _ := readyPreexistingLink(t)
	d.owner = func() (string, error) { return "", errFakeOwner }
	d.refresh()
	if got := d.Status().Blocked; got != blockBlueZRestart {
		t.Fatalf("blocked=%q", got)
	}
}

type fakeOwnerError struct{}

func (fakeOwnerError) Error() string { return "owner unavailable" }

var errFakeOwner = fakeOwnerError{}

func TestDeadMonitorBlocksAndDoesNotAdvertise(t *testing.T) {
	d, obs := readyPreexistingLink(t)
	obs.monitorFailed.Store(true)
	d.refresh()
	if got := d.Status().Blocked; got != blockMonitorDown {
		t.Fatalf("blocked=%q, quiero %q", got, blockMonitorDown)
	}
	if d.wantAdvertising() {
		t.Fatal("monitor caído no debe reanunciar")
	}
	if _, apiErr := d.SendKey("down"); apiErr == nil || apiErr.Status != 503 {
		t.Fatalf("SendKey con monitor caído=%v", apiErr)
	}

	// Same policy with no tracked link: a dead monitor must not advertise.
	obs2 := &linkObserver{}
	obs2.monitorFailed.Store(true)
	d2 := newTestDaemon(t, obs2)
	d2.bonded = true
	if d2.wantAdvertising() {
		t.Fatal("monitor caído sin enlace tampoco debe anunciar")
	}
}

func TestAdvertisingPolicy(t *testing.T) {
	cases := []struct {
		name    string
		bonded  bool
		stale   bool
		monitor bool
		tracked bool
		want    bool
	}{
		{"listo sin enlace", true, false, true, false, true},
		{"enlace activo", true, false, true, true, false},
		{"sin vínculo", false, false, true, false, false},
		{"bluez reiniciado", true, true, true, false, false},
		{"monitor caído", true, false, false, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			obs := &linkObserver{}
			obs.tracked = tc.tracked
			if !tc.monitor {
				obs.monitorFailed.Store(true)
			}
			d := &daemon{obs: obs, bonded: tc.bonded, bluezStale: tc.stale}
			if got := d.wantAdvertising(); got != tc.want {
				t.Fatalf("wantAdvertising=%v, quiero %v", got, tc.want)
			}
		})
	}
}
