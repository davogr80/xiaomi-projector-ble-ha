package main

import (
	"bytes"
	"errors"
	"testing"
)

func TestPowerReport(t *testing.T) {
	var reports [][]byte
	err := keyboardReport(0x66, func(report []byte) error {
		reports = append(reports, append([]byte(nil), report...))
		return nil
	}, func() {})
	if err != nil || len(reports) != 2 || !bytes.Equal(reports[0], []byte{0, 0, 0x66, 0, 0, 0, 0, 0}) || !bytes.Equal(reports[1], make([]byte, 8)) {
		t.Fatalf("want exactly Power then release; got %x (%v)", reports, err)
	}
}

func TestArrowGate(t *testing.T) {
	for _, tt := range []struct {
		name           string
		active, bonded bool
		peers          []string
		want           bool
	}{
		{"no subscription", false, true, []string{"xiaomi"}, false},
		{"no bond", true, false, []string{"xiaomi"}, false},
		{"no connection", true, true, nil, false},
		{"wrong peer", true, true, []string{"other"}, false},
		{"another connection", true, true, []string{"xiaomi", "other"}, false},
		{"one authorized subscribed peer", true, true, []string{"xiaomi"}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := arrowAllowed(tt.active, tt.bonded, "xiaomi", tt.peers); got != tt.want {
				t.Fatalf("allow = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestKeyboardReportTracksAcceptedPressEvenWhenReleaseFails(t *testing.T) {
	calls := 0
	accepted := false
	err := keyboardReportTracked(0x66, func(report []byte) error {
		calls++
		if calls == 2 {
			return errors.New("release failed")
		}
		return nil
	}, func() {}, func() { accepted = true })
	if !accepted || calls != 2 || err == nil {
		t.Fatalf("partial press not tracked: accepted=%v calls=%d err=%v", accepted, calls, err)
	}
}

func TestArrowReports(t *testing.T) {
	for _, failPress := range []bool{false, true} {
		var got [][]byte
		err := arrowRight(func(b []byte) error {
			got = append(got, bytes.Clone(b))
			if failPress && len(got) == 1 {
				return errors.New("write failed")
			}
			return nil
		}, func() {})
		if (err != nil) != failPress {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 2 || !bytes.Equal(got[0], []byte{0, 0, 0x4f, 0, 0, 0, 0, 0}) || !bytes.Equal(got[1], make([]byte, 8)) {
			t.Fatalf("unexpected reports: %x", got)
		}
	}
}
