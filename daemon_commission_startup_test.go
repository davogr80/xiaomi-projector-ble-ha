package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The 1 s supervisor must not finish a window while startCommission is still
// completing its D-Bus calls. Otherwise a 1 s window can be unregistered and
// have Pairable restored to false mid-startup, then re-enabled afterwards with
// no agent and no commissioning state.
// The startup path must acquire its own reservation. If the hot API got there
// first, opening the window must fail closed instead of adopting that
// reservation, overwriting the deadline and exporting the same Agent1 path.
func TestStartupCommissionRefusesForeignReservation(t *testing.T) {
	d := &daemon{commissionStarting: true}
	err := d.startCommission(time.Now().Add(time.Minute), "", pairingJustWorks)
	if err == nil || !strings.Contains(err.Error(), "commissioning_starting") {
		t.Fatalf("startup error=%v, want commissioning_starting refusal", err)
	}
	if d.commissioning {
		t.Fatal("a refused startup must not mark a window open")
	}
}

func TestHotCommissionDoesNotStealForeignReservation(t *testing.T) {
	d := &daemon{commissionStarting: true}
	apiErr := d.StartCommission(pairingJustWorks, time.Minute)
	if apiErr == nil || apiErr.Status != 409 || apiErr.Reason != "commissioning_starting" {
		t.Fatalf("api error=%+v, want 409/commissioning_starting", apiErr)
	}
	if d.commissioning {
		t.Fatal("a refused hot start must not mark a window open")
	}
}

// The helper assumes the reservation: it must neither take nor release one
// held by the caller, even on an early validation error.
func TestCommissionHelperDoesNotReleaseForeignReservation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pin")
	if err := os.WriteFile(path, []byte("123456"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := &daemon{commissionStarting: true}
	if err := d.startCommissionReserved(time.Now().Add(time.Minute), path, pairingPasskey); err == nil {
		t.Fatal("pre-existing FIFO must still be refused")
	}
	if !d.commissionStarting {
		t.Fatal("the helper released a reservation it never acquired")
	}
}

func TestCommissionCheckSkipsWhileStartCommissionRuns(t *testing.T) {
	until := time.Now().Add(-time.Second)
	d := &daemon{commissioning: true, commissionUntil: until, commissionStarting: true}
	d.commissionCheck()
	if !d.commissioning || !d.commissionUntil.Equal(until) {
		t.Fatalf("the supervisor must not clean up during startup: commissioning=%v until=%v",
			d.commissioning, d.commissionUntil)
	}
}
