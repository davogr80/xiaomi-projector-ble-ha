package main

import (
	"testing"
	"time"
)

func TestKickDecision(t *testing.T) {
	now := time.Now()
	old := now.Add(-time.Minute)
	z := time.Time{}
	if !kickDecision(now, old, z, z, 0, true, true, false, false) {
		t.Fatal("should kick")
	}
	cases := map[string]bool{
		"subscribed":    kickDecision(now, old, z, z, 0, true, true, true, false),
		"commissioning": kickDecision(now, old, z, z, 0, true, true, false, true),
		"unbonded":      kickDecision(now, old, z, z, 0, false, true, false, false),
		"too recent":    kickDecision(now, now.Add(-2*time.Second), z, z, 0, true, true, false, false),
		"max reached":   kickDecision(now, old, z, z, kickMax, true, true, false, false),
		"paused":        kickDecision(now, old, z, now.Add(time.Minute), 0, true, true, false, false),
		"gap":           kickDecision(now, old, now.Add(-5*time.Second), z, 1, true, true, false, false),
	}
	for k, v := range cases {
		if v {
			t.Errorf("%s must not kick", k)
		}
	}
}
