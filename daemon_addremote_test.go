package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// An add-on that is advertising with the configured ADB target but without a
// link must open Xiaomi's "Add remote" screen itself: the projector never
// reconnects to a passive advertisement after a Pi reboot.
func TestMaybeStartAddRemoteAfterAdvertisingWithoutLink(t *testing.T) {
	logs := captureADBLogs(t)
	const target = "10.23.4.5:5555"
	calls := stubADB(t, adbReply{output: []byte("Starting: Intent { act=com.xiaomi.mitv.settings.ADD_REMOTE }\n")})
	d := &daemon{
		adbTarget:       target,
		advertising:     true,
		commissioning:   true,
		connected:       false,
		addRemoteNextAt: time.Now().Add(-time.Second),
	}
	d.maybeStartAddRemote(time.Now())

	want := "-s " + target + " shell am start -W -a com.xiaomi.mitv.settings.ADD_REMOTE"
	if len(*calls) != 1 || strings.Join((*calls)[0], " ") != want {
		t.Fatalf("adb calls = %q, want exactly [%s]", *calls, want)
	}
	// One launch per backoff window, not one per 1 s supervisor tick.
	d.maybeStartAddRemote(time.Now())
	if len(*calls) != 1 {
		t.Fatalf("backoff must prevent a second launch, calls=%q", *calls)
	}
	text := logs.String()
	if !strings.Contains(text, "HOGPD_ADB_ADDREMOTE_START") || !strings.Contains(text, "HOGPD_ADB_ADDREMOTE_OK") {
		t.Fatalf("missing start/ok markers:\n%s", text)
	}
}

func TestMaybeStartAddRemoteRespectsLinkAndWindowState(t *testing.T) {
	for _, tc := range []struct {
		name          string
		commissioning bool
		connected     bool
		advertising   bool
		quiet         bool
		stale         bool
		target        string
		future        bool
	}{
		{"already_connected", true, true, true, false, false, "10.23.4.5:5555", false},
		{"not_advertising", true, false, false, false, false, "10.23.4.5:5555", false},
		{"not_commissioning", false, false, true, false, false, "10.23.4.5:5555", false},
		{"quiet_window", true, false, true, true, false, "10.23.4.5:5555", false},
		{"bluez_restarted", true, false, true, false, true, "10.23.4.5:5555", false},
		{"no_adb_target", true, false, true, false, false, "", false},
		{"before_delay", true, false, true, false, false, "10.23.4.5:5555", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := stubADB(t, adbReply{output: []byte("ok\n")})
			d := &daemon{
				adbTarget:       tc.target,
				commissioning:   tc.commissioning,
				advertising:     tc.advertising,
				connected:       tc.connected,
				bluezStale:      tc.stale,
				quietUntil:      map[bool]time.Time{true: time.Now().Add(time.Minute), false: {}}[tc.quiet],
				addRemoteNextAt: map[bool]time.Time{true: time.Now().Add(time.Minute), false: time.Now().Add(-time.Second)}[tc.future],
			}
			d.maybeStartAddRemote(time.Now())
			if len(*calls) != 0 {
				t.Fatalf("%s must not touch ADB, calls=%q", tc.name, *calls)
			}
		})
	}
}

func TestMaybeStartAddRemoteRetriesWhenADBIsOffline(t *testing.T) {
	logs := captureADBLogs(t)
	const target = "10.23.4.5:5555"
	calls := stubADB(t,
		adbReply{err: fmt.Errorf("ADB command failed: adb: device offline")},
		adbReply{err: fmt.Errorf("ADB command failed: adb: device offline")},
		adbReply{output: []byte("Starting: Intent { act=com.xiaomi.mitv.settings.ADD_REMOTE }\n")},
	)
	d := &daemon{adbTarget: target, commissioning: true, advertising: true, addRemoteNextAt: time.Now().Add(-time.Second)}
	d.maybeStartAddRemote(time.Now())

	want := []string{
		"-s " + target + " shell am start -W -a com.xiaomi.mitv.settings.ADD_REMOTE",
		"-s " + target + " shell am start -W -a com.xiaomi.mitv.settings.ADD_REMOTE",
		"-s " + target + " shell am start -W -a com.xiaomi.mitv.settings.ADD_REMOTE",
	}
	if len(*calls) != len(want) {
		t.Fatalf("adb calls = %q, want %q", *calls, want)
	}
	for i := range want {
		if strings.Join((*calls)[i], " ") != want[i] {
			t.Errorf("call %d = %q, want %q", i, (*calls)[i], want[i])
		}
	}
	text := logs.String()
	for _, marker := range []string{"HOGPD_ADB_ADDREMOTE_START", "HOGPD_ADB_SETTLE", "HOGPD_ADB_ADDREMOTE_OK"} {
		if !strings.Contains(text, marker) {
			t.Errorf("missing %q:\n%s", marker, text)
		}
	}
	if strings.Contains(text, "HOGPD_ADB_RECONNECT_OK") {
		t.Errorf("the no-op reconnect marker must not be used:\n%s", text)
	}
}

// Regression (verified in production 2026-11-29): a single adbCommandLimit
// (5s) shared across the whole am-start/disconnect/connect/retry sequence let
// a merely slow `adb connect` (observed ~4s against the real projector)
// starve the retried am start before it ever ran, surfacing as "context
// deadline exceeded" with HOGPD_ADB_ADDREMOTE_OK never logged. The sequence
// must get its own, larger budget (addRemoteSequenceLimit) independent of
// the per-call adbCommandLimit.
func TestAddRemoteDeadlineBudgetsTheWholeFourCallSequence(t *testing.T) {
	now := time.Now()
	got := addRemoteDeadline(now)
	if got.Sub(now) != addRemoteSequenceLimit {
		t.Fatalf("addRemoteDeadline budget = %v, want addRemoteSequenceLimit (%v)", got.Sub(now), addRemoteSequenceLimit)
	}
	// A slow `adb connect` close to one full adbCommandLimit must still leave
	// room for the retried am start that follows it. One adbCommandLimit of
	// total budget (the old bug) cannot: this is the numeric guardrail.
	if addRemoteSequenceLimit < 3*adbCommandLimit {
		t.Fatalf("addRemoteSequenceLimit=%v must cover at least 3 full-length adb calls (adbCommandLimit=%v) after the first fast failure",
			addRemoteSequenceLimit, adbCommandLimit)
	}
}
