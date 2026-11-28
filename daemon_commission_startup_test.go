package main

import (
	"testing"
	"time"
)

// The 1 s supervisor must not finish a window while startCommission is still
// completing its D-Bus calls. Otherwise a 1 s window can be unregistered and
// have Pairable restored to false mid-startup, then re-enabled afterwards with
// no agent and no commissioning state.
func TestCommissionCheckSkipsWhileStartCommissionRuns(t *testing.T) {
	until := time.Now().Add(-time.Second)
	d := &daemon{commissioning: true, commissionUntil: until, commissionStarting: true}
	d.commissionCheck()
	if !d.commissioning || !d.commissionUntil.Equal(until) {
		t.Fatalf("the supervisor must not clean up during startup: commissioning=%v until=%v",
			d.commissioning, d.commissionUntil)
	}
}
