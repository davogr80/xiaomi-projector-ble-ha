package main

import "testing"

func TestResumeBondedEncrypted(t *testing.T) {
	for _, tc := range []string{"ok", "otherHandle", "stop", "owner", "second", "lostBond", "noPrior", "plain", "encryptionLost"} {
		t.Run(tc, func(t *testing.T) {
			d, o := readyPreexistingLink(t)
			o.accept([]byte{3, 0, 0, 0, 6, 0, 5, 4, 0, 64, 0, 8})
			o.accept([]byte{3, 0, 0, 0, 21, 0, 62, 19, 1, 0, 65, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})
			if o.snapshot().generation != 2 {
				t.Fatal("missing new connection")
			}
			d.refresh()
			d.armed, d.captured, d.captureGen, _ = advanceCapture(true, d.armed, true, d.captured, 2, d.captureGen)
			if _, err := d.SendKey("right"); err == nil {
				t.Fatal("accepted before encryption")
			}
			h := byte(65)
			switch tc {
			case "otherHandle":
				h = 66
			case "stop":
				d.report.StopNotify("")
			case "owner":
				d.owner = func() (string, error) { return "new-owner", nil }
			case "second":
				d.facts = func() (bool, bool, []string, error) { return true, true, []string{string(d.peer), "other"}, nil }
			case "lostBond":
				old := d.facts
				d.facts = func() (bool, bool, []string, error) { return false, false, nil, nil }
				d.refresh()
				d.facts = old
			case "noPrior":
				d = newTestDaemon(t, o)
				d.report.subscribed.Store(true)
			}
			if tc != "plain" {
				o.accept([]byte{3, 0, 0, 0, 6, 0, 8, 4, 0, h, 0, 1})
			}
			d.refresh()
			if tc == "encryptionLost" {
				o.accept([]byte{3, 0, 0, 0, 6, 0, 8, 4, 0, h, 0, 0})
			}
			_, err := d.SendKey("right")
			if (err == nil) != (tc == "ok") {
				t.Fatalf("unexpected gate: %v", err)
			}
		})
	}
}
