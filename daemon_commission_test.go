package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestCommissioningAdvertisingWithoutBond(t *testing.T) {
	d := &daemon{obs: &linkObserver{}, bonded: false, commissioning: true}
	if !d.wantAdvertising() {
		t.Fatal("commissioning with no bond must advertise")
	}
	d.commissioning = false
	if d.wantAdvertising() {
		t.Fatal("no bond outside commissioning must not advertise")
	}
	d.commissioning = true
	d.obs.monitorFailed.Store(true)
	if d.wantAdvertising() {
		t.Fatal("dead monitor must not advertise")
	}
}

func TestCommissioningBlockedReason(t *testing.T) {
	d := newTestDaemon(t, &linkObserver{})
	d.commissioning = true
	d.facts = func() (bool, bool, []string, error) { return false, false, nil, nil }
	d.owner = func() (string, error) { return "owner", nil }
	d.bluezOwner = "owner"
	d.refresh()
	if d.Status().Blocked != blockCommissioning {
		t.Fatalf("blocked=%q", d.Status().Blocked)
	}
	if !d.Status().Commissioning {
		t.Fatal("state must expose commissioning")
	}
}

func TestCommissionAgentRejectsBlindMethods(t *testing.T) {
	peer := dbus.ObjectPath("/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF")
	a := &commissionAgent{d: &daemon{}, peer: peer}
	if err := a.RequestConfirmation(peer, 123456); err == nil {
		t.Fatal("RequestConfirmation must be rejected, never blind-accepted")
	}
	if _, err := a.RequestPasskey(dbus.ObjectPath("/org/bluez/hci0/dev_11_22_33_44_55_66")); err == nil {
		t.Fatal("passkey for a foreign peer must be rejected")
	}
	if err := a.RequestAuthorization(peer); err == nil {
		t.Fatal("RequestAuthorization must be rejected")
	}
}

func TestReadPasskeyFIFO(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pin")
	if err := os.WriteFile(path, []byte("012345\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	n, err := readPasskeyFIFO(path, time.Second)
	if err != nil || n != 12345 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if err := os.WriteFile(path, []byte("12ab56\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readPasskeyFIFO(path, time.Second); err == nil {
		t.Fatal("non-numeric passkey must fail")
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readPasskeyFIFO(path, 150*time.Millisecond); err == nil {
		t.Fatal("empty passkey must time out")
	}
}

func TestStartCommissionRefusesExistingFIFO(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pin")
	if err := os.WriteFile(path, []byte("123456"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := &daemon{}
	if err := d.startCommission(time.Now().Add(time.Minute), path, ""); err == nil {
		t.Fatal("pre-existing FIFO path must be refused")
	}
}

// A bond that already existed when the window opened is not evidence that this
// pairing attempt finished: closing there unregisters the agent while the peer
// may still be mid-pairing (the 2026-11-27 asymmetric bond).
func TestCommissionOutcomeRequiresBondFromThisWindow(t *testing.T) {
	until := time.Now().Add(time.Minute)
	cases := []struct {
		name                     string
		active, pairSeen, bonded bool
		bondedAtStart            bool
		want                     string
	}{
		{"pre-existing bond after passkey stays open", true, true, true, true, ""},
		{"bond created in this window closes", true, true, true, false, "bonded"},
		{"no passkey never closes on a bond", true, false, true, false, ""},
		{"inactive window", false, true, true, false, ""},
	}
	for _, c := range cases {
		if got := commissionOutcome(c.active, c.pairSeen, c.bonded, c.bondedAtStart, until, time.Now()); got != c.want {
			t.Fatalf("%s: got %q want %q", c.name, got, c.want)
		}
	}
	if got := commissionOutcome(true, true, true, true, time.Now().Add(-time.Second), time.Now()); got != "timeout" {
		t.Fatalf("deadline must still close the window, got %q", got)
	}
}

// BlueZ blocks the pairing on RequestPasskey, so it must never wait past the
// window that justified the agent.
func TestRequestPasskeyHonoursWindowDeadline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pin")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d := &daemon{passkeyFIFO: path, commissionUntil: time.Now().Add(200 * time.Millisecond)}
	a := &commissionAgent{d: d, peer: dbus.ObjectPath("/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF")}
	start := time.Now()
	if _, err := a.RequestPasskey(a.peer); err == nil {
		t.Fatal("empty FIFO must fail")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("passkey wait %v outlived the window", elapsed)
	}
}

func TestRequestPasskeyRefusesExpiredWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pin")
	if err := os.WriteFile(path, []byte("123456"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := &daemon{passkeyFIFO: path, commissionUntil: time.Now().Add(-time.Second)}
	a := &commissionAgent{d: d, peer: dbus.ObjectPath("/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF")}
	if _, err := a.RequestPasskey(a.peer); err == nil {
		t.Fatal("expired window must reject the passkey request")
	}
}

// Cancel must release the blocked RequestPasskey instead of leaving it to read
// a stale code from the FIFO on a later attempt.
func TestCancelAbortsPendingPasskey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pin")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d := &daemon{passkeyFIFO: path, commissionUntil: time.Now().Add(time.Minute)}
	a := &commissionAgent{d: d, peer: dbus.ObjectPath("/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF")}
	done := make(chan error, 1)
	go func() {
		_, err := a.RequestPasskey(a.peer)
		done <- err
	}()
	time.Sleep(150 * time.Millisecond)
	a.Cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled passkey wait must fail")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Cancel did not release the pending passkey wait")
	}
	d.mu.Lock()
	pending := d.passkeyPending
	d.mu.Unlock()
	if pending != nil {
		t.Fatal("pending passkey wait must be cleared")
	}
}

// SubmitPasskey is the only way the HTTP API (and therefore anything outside
// the container) can answer a RequestPasskey: the add-on has no shell to
// `echo` into the FIFO by hand. It must reject bad input and absent windows
// without ever touching the filesystem, and it must actually unblock a live
// RequestPasskey wait when one is pending.
func TestSubmitPasskeyRejectsWithoutPendingWindow(t *testing.T) {
	d := &daemon{}
	if err := d.SubmitPasskey("123456"); err == nil || err.Code != "no_passkey_pending" {
		t.Fatalf("err=%v, quiero no_passkey_pending", err)
	}
}

func TestSubmitPasskeyRejectsNonSixDigits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pin")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d := &daemon{commissioning: true, passkeyFIFO: path, passkeyPending: make(chan struct{})}
	for _, bad := range []string{"", "12345", "1234567", "12a456"} {
		if err := d.SubmitPasskey(bad); err == nil || err.Code != "invalid_passkey" {
			t.Fatalf("pin=%q err=%v, quiero invalid_passkey", bad, err)
		}
	}
}

// End to end: RequestPasskey is blocked reading the FIFO exactly as BlueZ
// would leave it, and SubmitPasskey (the HTTP path) delivers the code that
// unblocks it, same as a manual `echo 123456 > fifo` would.
func TestSubmitPasskeyUnblocksRequestPasskey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pin")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d := &daemon{passkeyFIFO: path, commissioning: true, commissionUntil: time.Now().Add(time.Minute)}
	a := &commissionAgent{d: d, peer: dbus.ObjectPath("/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF")}
	type result struct {
		n   uint32
		err *dbus.Error
	}
	done := make(chan result, 1)
	go func() {
		n, err := a.RequestPasskey(a.peer)
		done <- result{n, err}
	}()
	// Give RequestPasskey time to register the pending wait and open the
	// FIFO for reading before SubmitPasskey opens it for writing.
	time.Sleep(150 * time.Millisecond)
	if err := d.SubmitPasskey("654321"); err != nil {
		t.Fatalf("SubmitPasskey: %v", err)
	}
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatalf("RequestPasskey err=%v", r.err)
		}
		if r.n != 654321 {
			t.Fatalf("n=%d, quiero 654321", r.n)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("SubmitPasskey did not unblock RequestPasskey")
	}
}

func TestPairingCapability(t *testing.T) {
	for method, want := range map[string]string{
		"":               "KeyboardOnly",
		pairingPasskey:   "KeyboardOnly",
		pairingADB:       "KeyboardOnly",
		pairingJustWorks: "NoInputNoOutput",
	} {
		got, err := pairingCapability(method)
		if err != nil || got != want {
			t.Errorf("method %q: capability=%q err=%v, want %q", method, got, err, want)
		}
	}
	if _, err := pairingCapability("invalid"); err == nil {
		t.Fatal("unknown pairing method must be rejected")
	}
}

func TestCommissionAgentConfirmation(t *testing.T) {
	peer := dbus.ObjectPath("/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF")
	other := dbus.ObjectPath("/org/bluez/hci0/dev_11_22_33_44_55_66")
	open := time.Now().Add(time.Minute)
	for _, tc := range []struct {
		name      string
		justWorks bool
		caller    dbus.ObjectPath
		active    bool
		until     time.Time
		accept    bool
	}{
		{"passkey default", false, peer, true, open, false},
		{"justworks matching peer", true, peer, true, open, true},
		{"justworks foreign peer", true, other, true, open, false},
		{"justworks expired", true, peer, true, time.Now().Add(-time.Second), false},
		{"justworks closed", true, peer, false, open, false},
		{"justworks missing deadline", true, peer, true, time.Time{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &daemon{commissioning: tc.active, commissionUntil: tc.until}
			a := &commissionAgent{d: d, peer: peer, justWorks: tc.justWorks}
			err := a.RequestConfirmation(tc.caller, 123456)
			if tc.accept {
				if err != nil {
					t.Fatalf("confirmation failed: %v", err)
				}
				if got := commissionOutcome(d.commissioning, d.pairSeen, true, false, d.commissionUntil, time.Now()); got != "bonded" {
					t.Fatalf("outcome=%q, want bonded", got)
				}
			} else if err == nil || err.Name != "org.bluez.Error.Rejected" {
				t.Fatalf("confirmation returned %v, want Rejected", err)
			}
			if d.pairSeen != tc.accept {
				t.Fatalf("pairSeen=%v, want %v", d.pairSeen, tc.accept)
			}
		})
	}
}

func TestCommissionAgentAuthorization(t *testing.T) {
	peer := dbus.ObjectPath("/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF")
	other := dbus.ObjectPath("/org/bluez/hci0/dev_11_22_33_44_55_66")
	open := time.Now().Add(time.Minute)
	for _, tc := range []struct {
		name      string
		justWorks bool
		caller    dbus.ObjectPath
		active    bool
		until     time.Time
		accept    bool
	}{
		{"passkey default", false, peer, true, open, false},
		{"justworks matching peer", true, peer, true, open, true},
		{"justworks foreign peer", true, other, true, open, false},
		{"justworks expired", true, peer, true, time.Now().Add(-time.Second), false},
		{"justworks closed", true, peer, false, open, false},
		{"justworks missing deadline", true, peer, true, time.Time{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &daemon{commissioning: tc.active, commissionUntil: tc.until}
			a := &commissionAgent{d: d, peer: peer, justWorks: tc.justWorks}
			err := a.RequestAuthorization(tc.caller)
			if tc.accept {
				if err != nil {
					t.Fatalf("authorization failed: %v", err)
				}
				if got := commissionOutcome(d.commissioning, d.pairSeen, true, false, d.commissionUntil, time.Now()); got != "bonded" {
					t.Fatalf("outcome=%q, want bonded", got)
				}
			} else if err == nil || err.Name != "org.bluez.Error.Rejected" {
				t.Fatalf("authorization returned %v, want Rejected", err)
			}
			if d.pairSeen != tc.accept {
				t.Fatalf("pairSeen=%v, want %v", d.pairSeen, tc.accept)
			}
		})
	}
}

func TestCommissionAgentAuthorizationRejectsADBMode(t *testing.T) {
	peer := dbus.ObjectPath("/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF")
	d := &daemon{commissioning: true, commissionUntil: time.Now().Add(time.Minute)}
	a := &commissionAgent{d: d, peer: peer, adbPasskey: true}
	if err := a.RequestAuthorization(peer); err == nil || err.Name != "org.bluez.Error.Rejected" {
		t.Fatalf("ADB authorization returned %v, want Rejected", err)
	}
	if d.pairSeen {
		t.Fatal("ADB mode must not accept an unauthenticated authorization")
	}
}

func TestJustWorksRejectsOtherAgentMethods(t *testing.T) {
	peer := dbus.ObjectPath("/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF")
	path := filepath.Join(t.TempDir(), "pin")
	if err := os.WriteFile(path, []byte("123456"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := &daemon{commissioning: true, commissionUntil: time.Now().Add(time.Minute), passkeyFIFO: path}
	a := &commissionAgent{d: d, peer: peer, justWorks: true}
	_, passkeyErr := a.RequestPasskey(peer)
	_, pinErr := a.RequestPinCode(peer)
	for method, err := range map[string]*dbus.Error{
		"RequestPasskey":   passkeyErr,
		"RequestPinCode":   pinErr,
		"DisplayPinCode":   a.DisplayPinCode(peer, "123456"),
		"DisplayPasskey":   a.DisplayPasskey(peer, 123456, 0),
		"AuthorizeService": a.AuthorizeService(peer, "1812"),
	} {
		if err == nil || err.Name != "org.bluez.Error.Rejected" {
			t.Errorf("%s returned %v, want Rejected", method, err)
		}
	}
}
