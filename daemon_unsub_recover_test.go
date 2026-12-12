package main

import (
	"testing"
	"time"
)

func TestUnsubRecoverDecision(t *testing.T) {
	now := time.Now()
	old := now.Add(-time.Minute)
	z := time.Time{}
	if !unsubRecoverDecision(now, old, z, true, true, true, true, false, false) {
		t.Fatal("should recover")
	}
	for k, v := range map[string]bool{
		"no autorebond": unsubRecoverDecision(now, old, z, false, true, true, true, false, false),
		"no adb":        unsubRecoverDecision(now, old, z, true, false, true, true, false, false),
		"unbonded":      unsubRecoverDecision(now, old, z, true, true, false, true, false, false),
		"not connected": unsubRecoverDecision(now, old, z, true, true, true, false, false, false),
		"subscribed":    unsubRecoverDecision(now, old, z, true, true, true, true, true, false),
		"commissioning": unsubRecoverDecision(now, old, z, true, true, true, true, false, true),
		"too soon":      unsubRecoverDecision(now, now.Add(-5*time.Second), z, true, true, true, true, false, false),
		"backoff":       unsubRecoverDecision(now, old, now.Add(-time.Minute), true, true, true, true, false, false),
	} {
		if v {
			t.Errorf("%s must not recover", k)
		}
	}
}
