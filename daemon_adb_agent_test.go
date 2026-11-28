package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestRequestPasskeyUsesADBForSelectedMethod(t *testing.T) {
	dir := t.TempDir()
	adbPath := filepath.Join(dir, "adb")
	script := `#!/bin/sh
if [ "$1" = "connect" ]; then exit 0; fi
printf '%s' '<?xml version="1.0"?><hierarchy><node text="012345"/></hierarchy>'
`
	if err := os.WriteFile(adbPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)

	peer := dbus.ObjectPath("/org/bluez/hci0/dev_AA_BB_CC_DD_EE_01")
	d := &daemon{adbTarget: "10.23.4.5:5555", commissionUntil: time.Now().Add(time.Minute), commissioning: true}
	a := &commissionAgent{d: d, peer: peer, adbPasskey: true}
	got, err := a.RequestPasskey(peer)
	if err != nil || got != 12345 {
		t.Fatalf("passkey=%d err=%v, want 12345", got, err)
	}
	if !d.pairSeen {
		t.Fatal("successful ADB passkey must mark this commissioning window as having a passkey")
	}
	if d.passkeyFIFO != "" {
		t.Fatal("ADB pairing must not create or use the manual FIFO")
	}
}

func TestRequestPasskeyRejectsADBOutsideCommissionWindow(t *testing.T) {
	dir := t.TempDir()
	adbPath := filepath.Join(dir, "adb")
	script := `#!/bin/sh
if [ "$1" = "connect" ]; then exit 0; fi
printf '%s' '<?xml version="1.0"?><hierarchy><node text="012345"/></hierarchy>'
`
	if err := os.WriteFile(adbPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	peer := dbus.ObjectPath("/org/bluez/hci0/dev_AA_BB_CC_DD_EE_01")
	d := &daemon{adbTarget: "10.23.4.5:5555"}
	a := &commissionAgent{d: d, peer: peer, adbPasskey: true}
	if _, err := a.RequestPasskey(peer); err == nil {
		t.Fatal("RequestPasskey must reject ADB reads outside an active commissioning window")
	}
}

func TestValidatePairingSettingsRequiresADBTargetOnlyForADBMode(t *testing.T) {
	if err := validatePairingSettings(pairingPasskey, ""); err != nil {
		t.Fatalf("manual passkey should not require ADB target: %v", err)
	}
	if err := validatePairingSettings(pairingJustWorks, ""); err != nil {
		t.Fatalf("JustWorks should not require ADB target: %v", err)
	}
	if err := validatePairingSettings(pairingADB, ""); err == nil {
		t.Fatal("ADB mode without target must be rejected")
	}
	if err := validatePairingSettings(pairingADB, "10.23.4.5:5555"); err != nil {
		t.Fatalf("ADB mode with local target should be accepted: %v", err)
	}
}
