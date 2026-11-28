package main

import (
	"os"
	"syscall"
	"testing"
	"time"
)

func TestPairModeWindowIsTheValidated150Seconds(t *testing.T) {
	if got := modeDuration("pair"); got != 150*time.Second {
		t.Fatalf("pair window = %s, want 150s (the window validated in the field)", got)
	}
}

func TestOtherModeWindowsAreUnchanged(t *testing.T) {
	cases := map[string]time.Duration{
		"default":    110 * time.Second,
		"pair-power": 150 * time.Second,
		"keys":       180 * time.Second,
		"pair-keys":  150 * time.Second,
	}
	for mode, want := range cases {
		if got := modeDuration(mode); got != want {
			t.Errorf("%s window = %s, want %s", mode, got, want)
		}
	}
}

func TestPairWindowUnwindsOnSignals(t *testing.T) {
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			ctx, stop := pairSignalContext()
			defer stop()
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				waitPairWindow(ctx, 150*time.Second)
			}()
			process, err := os.FindProcess(os.Getpid())
			if err != nil {
				t.Fatal(err)
			}
			if err := process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			select {
			case <-finished:
				if ctx.Err() == nil {
					t.Fatal("pair window exited without signal cancellation")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("pair window did not unwind")
			}
		})
	}
}
