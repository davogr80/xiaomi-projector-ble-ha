package main

import (
	"sync"
	"testing"
	"time"
)

// The hot endpoint must never let two concurrent POSTs both reach
// startCommission and export/register the same Agent1 path.
func TestCommissionReservationIsAtomic(t *testing.T) {
	d := &daemon{}
	const n = 8
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan *apiError, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results <- d.reserveCommissionStart(time.Now())
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	granted, conflicts := 0, 0
	for err := range results {
		switch {
		case err == nil:
			granted++
		case err.Status == 409:
			conflicts++
		default:
			t.Fatalf("unexpected error %+v", err)
		}
	}
	if granted != 1 || conflicts != n-1 {
		t.Fatalf("granted=%d conflicts=%d, want 1/%d", granted, conflicts, n-1)
	}
	if !d.commissionStarting {
		t.Fatal("the winning reservation must stay held until released")
	}
	if err := d.reserveCommissionStart(time.Now()); err == nil || err.Reason != "commissioning_starting" {
		t.Fatalf("second reservation error=%+v, want commissioning_starting", err)
	}
	d.releaseCommissionStart()
	if err := d.reserveCommissionStart(time.Now()); err != nil {
		t.Fatalf("after release reservation must succeed again: %+v", err)
	}
}

// An expired window that commissionCheck has not cleaned up yet is still an
// active agent: refuse it without clearing state, touching the agent or
// resetting the deadline. The supervisor owns that cleanup.
func TestCommissionReservationRejectsActiveAndExpiredWithoutMutation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		until  time.Time
		reason string
	}{
		{"activa", time.Now().Add(time.Minute), "commissioning_active"},
		{"expirada_sin_limpiar", time.Now().Add(-time.Minute), "commissioning_expired_pending_cleanup"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &daemon{commissioning: true, commissionUntil: tc.until}
			before := d.commissionUntil
			err := d.reserveCommissionStart(time.Now())
			if err == nil || err.Status != 409 || err.Reason != tc.reason {
				t.Fatalf("error=%+v, want 409/%s", err, tc.reason)
			}
			if !d.commissioning || !d.commissionUntil.Equal(before) || d.commissionStarting {
				t.Fatalf("must not mutate the window: commissioning=%v until=%v starting=%v",
					d.commissioning, d.commissionUntil, d.commissionStarting)
			}
		})
	}
}
