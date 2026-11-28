package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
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

// El modo ADB no amplía rutas: stdin sigue siendo exclusivo del modo passkey.
// Una línea esperando ahí no debe completar un alta ADB aunque ADB esté caído;
// la FIFO/API es el único rescate manual de esta ventana.
func TestRequestPasskeyADBDoesNotConsumeStdin(t *testing.T) {
	captureADBLogs(t)
	stubADB(t, adbReply{err: fmt.Errorf("adb: failed to connect to '10.23.4.5:5555': Connection refused")})

	peer := dbus.ObjectPath("/org/bluez/hci0/dev_AA_BB_CC_DD_EE_01")
	d := &daemon{
		adbTarget:       "10.23.4.5:5555",
		commissionUntil: time.Now().Add(150 * time.Millisecond),
		commissioning:   true,
		passkeyFIFO:     filepath.Join(t.TempDir(), "unused-pin"),
		stdinLines:      make(chan string, 1),
		stdinStarted:    true,
	}
	d.stdinLines <- "246810\n"
	a := &commissionAgent{d: d, peer: peer, adbPasskey: true}

	if n, err := a.RequestPasskey(peer); err == nil {
		t.Fatalf("ADB mode must not take the code from stdin: passkey=%d", n)
	}
	if len(d.stdinLines) != 1 {
		t.Fatal("the stdin line must be left untouched in ADB mode")
	}
}

func TestRequestPasskeyADBFallsBackToFIFO(t *testing.T) {
	captureADBLogs(t)
	stubADB(t, adbReply{err: fmt.Errorf("adb: device offline")})

	peer := dbus.ObjectPath("/org/bluez/hci0/dev_AA_BB_CC_DD_EE_01")
	fifo := filepath.Join(t.TempDir(), "pin")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	d := &daemon{
		adbTarget:       "10.23.4.5:5555",
		commissionUntil: time.Now().Add(time.Minute),
		commissioning:   true,
		passkeyFIFO:     fifo,
		stdinLines:      make(chan string, 1),
		stdinStarted:    true,
	}
	go func() {
		time.Sleep(50 * time.Millisecond)
		fd, err := unix.Open(fifo, unix.O_WRONLY, 0)
		if err != nil {
			return
		}
		_, _ = unix.Write(fd, []byte("135790\n"))
		unix.Close(fd)
	}()

	a := &commissionAgent{d: d, peer: peer, adbPasskey: true}
	got, err := a.RequestPasskey(peer)
	if err != nil || got != 135790 {
		t.Fatalf("passkey=%d err=%v, want 135790 from the FIFO with ADB offline", got, err)
	}
}

// ADB mode keeps the manual FIFO available, so `POST /commission/pin` is not a
// guaranteed 409 while the projector's PIN is on screen. Never an HTTP 200 as
// proof: the value has to be written and then read back by RequestPasskey.
func TestStartCommissionADBCreatesPasskeyFIFO(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "pin")
	got, err := ensurePasskeyFIFO(pairingADB, fifo)
	if err != nil {
		t.Fatalf("ADB mode must not fail on FIFO creation: %v", err)
	}
	if got != fifo {
		t.Fatalf("fifo=%q, want %q", got, fifo)
	}
	info, err := os.Stat(fifo)
	if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("ADB mode did not create the passkey FIFO: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("FIFO mode=%o, want 0600", perm)
	}
}

func TestEnsurePasskeyFIFOPolicy(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "pin")
	if got, err := ensurePasskeyFIFO(pairingJustWorks, fifo); err != nil || got != "" {
		t.Fatalf("JustWorks must not create a FIFO: got=%q err=%v", got, err)
	}
	if _, err := os.Stat(fifo); err == nil {
		t.Fatal("JustWorks created a FIFO")
	}
	if _, err := ensurePasskeyFIFO(pairingPasskey, ""); err == nil {
		t.Fatal("manual passkey mode without a path must still fail")
	}
	if err := os.WriteFile(fifo, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ensurePasskeyFIFO(pairingPasskey, fifo); err == nil {
		t.Fatal("manual passkey mode must still refuse a pre-existing path")
	}
	// ADB mode treats an unusable path as "no FIFO", never as a dead window.
	if got, err := ensurePasskeyFIFO(pairingADB, fifo); err != nil || got != "" {
		t.Fatalf("ADB mode must tolerate a stale path: got=%q err=%v", got, err)
	}
	if got, err := ensurePasskeyFIFO(pairingADB, ""); err != nil || got != "" {
		t.Fatalf("ADB mode without a configured FIFO must be valid: got=%q err=%v", got, err)
	}
	if got, err := ensurePasskeyFIFO(pairingADB, filepath.Join(t.TempDir(), "missing", "pin")); err != nil || got != "" {
		t.Fatalf("ADB mode must tolerate an unusable FIFO directory: got=%q err=%v", got, err)
	}
}

// A closed stdin is the evidence that Supervisor's app_stdin cannot reach the
// process; it must be reported once, and it must not abort the window.
func TestStdinClosedIsLoggedOnceWithoutBreakingTheWindow(t *testing.T) {
	d := &daemon{stdinLines: make(chan string), stdinStarted: true}
	close(d.stdinLines)
	if _, err := d.readPasskeyStdin(50*time.Millisecond, nil); err == nil {
		t.Fatal("a closed stdin must not yield a passkey")
	}
	if d.noteStdinClosed() {
		t.Fatal("the closed-stdin diagnostic must be reported only once")
	}
	if _, err := d.readPasskeyStdin(50*time.Millisecond, nil); err == nil {
		t.Fatal("a closed stdin must keep failing closed")
	}
}

// `POST /commission/pin` must not be reported as delivered just because the
// handler answers 200: the value has to come out of RequestPasskey. In ADB mode
// the FIFO exists, so the API route stays open even when ADB is offline.
func TestSubmitPasskeyReachesADBModeWindow(t *testing.T) {
	captureADBLogs(t)
	stubADB(t, adbReply{err: fmt.Errorf("adb: device offline")})

	peer := dbus.ObjectPath("/org/bluez/hci0/dev_AA_BB_CC_DD_EE_01")
	fifo := filepath.Join(t.TempDir(), "pin")
	if _, err := ensurePasskeyFIFO(pairingADB, fifo); err != nil {
		t.Fatal(err)
	}
	d := &daemon{
		adbTarget:       "10.23.4.5:5555",
		commissionUntil: time.Now().Add(time.Minute),
		commissioning:   true,
		passkeyFIFO:     fifo,
		stdinLines:      make(chan string, 1),
		stdinStarted:    true,
	}
	a := &commissionAgent{d: d, peer: peer, adbPasskey: true}

	type outcome struct {
		n   uint32
		err *dbus.Error
	}
	done := make(chan outcome, 1)
	go func() {
		n, err := a.RequestPasskey(peer)
		done <- outcome{n, err}
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		d.mu.Lock()
		pending := d.passkeyPending != nil
		d.mu.Unlock()
		if pending {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("RequestPasskey never registered a pending passkey wait")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if apiErr := d.SubmitPasskey("112233"); apiErr != nil {
		t.Fatalf("SubmitPasskey rejected the code: %+v", apiErr)
	}
	select {
	case out := <-done:
		if out.err != nil || out.n != 112233 {
			t.Fatalf("passkey=%d err=%v, want 112233 delivered to RequestPasskey", out.n, out.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the submitted passkey never reached RequestPasskey")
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
