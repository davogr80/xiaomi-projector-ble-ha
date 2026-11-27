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
	if err := d.startCommission(time.Now().Add(time.Minute), path); err == nil {
		t.Fatal("pre-existing FIFO path must be refused")
	}
}
