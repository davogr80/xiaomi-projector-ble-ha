package main

import (
	"testing"
)

func TestReverseMAC(t *testing.T) {
	got, err := reverseMAC("12:5e:d3:7c:80:9b")
	if err != nil {
		t.Fatalf("reverseMAC returned error: %v", err)
	}
	want := []byte{0x9b, 0x80, 0x7c, 0xd3, 0x5e, 0x12}
	if len(got) != len(want) {
		t.Fatalf("len=%d want %d (% x)", len(got), len(want), got)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("got % x want % x", got, want)
		}
	}
}

// The canonical form accepted everywhere upstream (options.json, run.sh env exports) is the
// lowercase/uppercase colon-separated address; dashes are not part of that contract and must be
// rejected rather than silently mis-parsed.
func TestReverseMACDashFormRejected(t *testing.T) {
	if _, err := reverseMAC("A1-B2-C3-D4-E5-F6"); err == nil {
		t.Fatal("dash-separated MAC should be rejected (colon-only canonical form)")
	}
}

func TestReverseMACValidation(t *testing.T) {
	cases := []string{
		"",                  // empty -> six octets expected, zero found
		"12:5e:d3:7c:80",    // five octets
		"12:5e:d3:7c:80:",   // empty trailing field defeats the split count
		"zz:5e:d3:7c:80:9b", // bad hex pair (ParseUint base 16 fails on z)
	}
	for _, tc := range cases {
		_, err := reverseMAC(tc)
		if err == nil {
			t.Errorf("reverseMAC(%q): expected error, got none", tc)
		}
	}
}

func TestHCIEventStatus(t *testing.T) {
	type frame struct {
		name       string
		raw        []byte
		status     int
		identified bool
	}
	frames := []frame{
		{"command status ok", []byte{0x03, 0xff, 0x00}, 0x00, true},
		{"command status nonzero", []byte{0x04, 0x0a, 0x13}, 0x13, true},
		{"too short", []byte{0x03}, 0x00, false},                // len < 3 -> unknown regardless of opcode byte
		{"unknown lead", []byte{0xff, 0xaa, 0x00}, 0x00, false}, // unidentified -> degrade silently
	}
	for _, f := range frames {
		rc, id := hciEventStatus(f.raw)
		if id != f.identified {
			t.Errorf("%s: identified=%v want %v", f.name, id, f.identified)
		}
		if f.identified && rc != f.status {
			t.Errorf("%s: rc=0x%02X want 0x%02X", f.name, rc, f.status&0xFF)
		}
	}
}

func TestDevIndexFromEnv(t *testing.T) {
	valid := []struct {
		raw string
		idx int
	}{
		{"", 0},      // empty => default controller 0
		{"0", 0},     // explicit zero
		{"7", 7},     // plain index
		{"hci1", 1},  // prefixed form (prefix trimmed case-insensitively)
		{"HCI3", 3},  // uppercase prefix + digit body
		{"hci 9", 9}, // inner space tolerated by the trim loop
	}
	for _, tc := range valid {
		got, err := devIndexFromEnv(tc.raw)
		if err != nil || got != tc.idx {
			t.Errorf("devIndexFromEnv(%q)=%d,%v want %d,nil", tc.raw, got, err, tc.idx)
		}
	}
	bad := []string{
		"hci",    // no digits after prefix
		"64",     // out of range upper bound (63 is max)
		"-1",     // negative caught by Atoi then rejected by the range check
		"x",      // junk
		"1.5",    // fractional not supported by Atoi base 10
		"hci63a", // trailing junk defeats both prefixes
	}
	for _, raw := range bad {
		if _, err := devIndexFromEnv(raw); err == nil {
			t.Errorf("devIndexFromEnv(%q): expected error, got none", raw)
		}
	}
}
