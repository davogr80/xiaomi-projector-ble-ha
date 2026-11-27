package main

import (
	"testing"

	"github.com/godbus/dbus/v5"
)

// newTestDaemon builds a daemon wired to injected facts and emit, with no
// D-Bus connection, no HCI socket and no radio.
func newTestDaemon(t *testing.T, obs *linkObserver) *daemon {
	t.Helper()
	d := &daemon{
		peer:   dbus.ObjectPath("/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF"),
		obs:    obs,
		report: &arrowReport{},
	}
	d.facts = func() (bool, bool, []string, error) {
		return true, true, []string{"/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF"}, nil
	}
	d.emitReport = func([]byte) error { return nil }
	return d
}

// TestRefreshDoesNotDoubleUnlock covers B1: refresh must return with the mutex
// unlocked exactly once on every path.
func TestRefreshDoesNotDoubleUnlock(t *testing.T) {
	d := newTestDaemon(t, &linkObserver{})
	d.refresh() // panics with "sync: Unlock of unlocked mutex" before the fix
	if d.Status().Blocked == "" {
		t.Log("sin vínculo HCI el bloqueo es esperado; lo importante es no hacer panic")
	}
}

// TestPreexistingLinkGenerationZero covers B2: observeLink marks a pre-existing
// link as tracked with generation 0. A subscription on that link must still be
// trusted; before the fix the capture sentinel stayed 0 and every key got 409.
func TestPreexistingLinkGenerationZero(t *testing.T) {
	obs := &linkObserver{}
	obs.handle = 0x0040
	obs.tracked = true // exactly what observeLink seeds for an existing link
	d := newTestDaemon(t, obs)
	d.report.subscribed.Store(true)
	d.armed = true
	// Exactly what the monitor does on its first tick for this link.
	armed, captured, capture, _ := advanceCapture(true, true, true, false, obs.snapshot().generation, d.captureGen)
	d.armed, d.captured, d.captureGen = armed, captured, capture
	if d.captureGen != 0 || !d.captured {
		t.Fatalf("precondición: capture=%d captured=%v", d.captureGen, d.captured)
	}
	d.refresh()
	if got := d.Status().Blocked; got != "" {
		t.Fatalf("enlace preexistente bloqueado: %q", got)
	}
	if _, apiErr := d.SendKey("right"); apiErr != nil {
		t.Fatalf("SendKey=%v (%s/%s)", apiErr, apiErr.Code, apiErr.Reason)
	}
}
