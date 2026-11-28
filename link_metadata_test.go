package main

import (
	"strings"
	"sync"
	"testing"
)

func TestLinkMetadata(t *testing.T) {
	const handle = 0x0040
	// Synthetic target, adapter=0, handle=0x0040. No pairing messages or keys.
	peer := [6]byte{6, 5, 4, 3, 2, 1}
	d := linkObserver{peer: peer}
	mk := func(op byte, payload ...byte) []byte {
		return append([]byte{op, 0, 0, 0, byte(len(payload)), 0}, payload...)
	}
	if msg := d.accept(mk(3, 0x3e, 19, 1, 0, handle, 0, 1, 0, 6, 5, 4, 3, 2, 1, 0, 0, 0, 0, 0, 0)); !strings.Contains(msg, "CONNECTED") {
		t.Fatalf("target connect not seen: %q", msg)
	}
	if msg := d.accept(mk(3, 5, 4, 0, 0x41, 0, 0x13)); msg != "" {
		t.Fatalf("other handle leaked: %q", msg)
	}
	if msg := d.accept(mk(2, 6, 4, 3, handle, 0, 0x13)); !strings.Contains(msg, "LOCAL_DISCONNECT_COMMAND") {
		t.Fatalf("local request not seen: %q", msg)
	}
	if msg := d.accept(mk(3, 5, 4, 0, handle, 0, 0x13)); !strings.Contains(msg, "reason=0x13") {
		t.Fatalf("disconnect reason not seen: %q", msg)
	}
	if msg := d.accept(mk(3, 5, 4, 0, handle, 0, 0x13)); msg != "" {
		t.Fatalf("stale handle reused: %q", msg)
	}
	if msg := d.accept(mk(4, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9)); msg != "" {
		t.Fatalf("ACL must not be logged: %q", msg)
	}
}

func TestDiagnosticMetadata(t *testing.T) {
	peer := [6]byte{6, 5, 4, 3, 2, 1}
	d := linkObserver{peer: peer, handle: 0x40, tracked: true}
	mk := func(kind byte, data ...byte) []byte {
		return append([]byte{kind, 0, 0, 0, byte(len(data)), 0}, data...)
	}
	att := mk(4, 0x40, 0x20, 7, 0, 3, 0, 4, 0, 0x0a, 0x13, 0)
	if got := d.accept(att); got != "ATT direction=TX handle=0x0040 opcode=0x0a" {
		t.Fatalf("ATT metadata absent or excess: %q", got)
	}
	ind := mk(5, 0x40, 0x20, 9, 0, 5, 0, 4, 0, 0x1d, 0x13, 0, 0xde, 0xad)
	if got := d.accept(ind); got != "ATT direction=RX handle=0x0040 opcode=0x1d" || strings.Contains(got, "dead") {
		t.Fatalf("ATT metadata absent or contains payload: %q", got)
	}
	for name, frame := range map[string][]byte{
		"unknown handle": mk(4, 0x41, 0x20, 7, 0, 3, 0, 4, 0, 0x0a, 0x13, 0),
		"SMP":            mk(5, 0x40, 0x20, 7, 0, 3, 0, 6, 0, 0x0a, 0x13, 0),
		"continuation":   mk(5, 0x40, 0x10, 7, 0, 3, 0, 4, 0, 0x0a, 0x13, 0),
		"notification":   mk(5, 0x40, 0x20, 7, 0, 3, 0, 4, 0, 0x1b, 0x13, 0),
		"invalid length": mk(5, 0x40, 0x30, 5, 0, 8, 0, 4, 0, 0x0b),
	} {
		if got := d.accept(frame); got != "" {
			t.Errorf("%s was not filtered: %q", name, got)
		}
	}
	if got := d.accept(mk(16, 0x23, 0, 0, 0, 0x14, 0, 6, 5, 4, 3, 2, 1, 1)); got != "MGMT_DISCONNECT cookie=0x00000023" {
		t.Fatalf("MGMT request not identified: %q", got)
	}
	if got := d.accept(mk(16, 0x23, 0, 0, 0, 0x14, 0, 7, 5, 4, 3, 2, 1, 1)); got != "" {
		t.Fatalf("non-peer MGMT reported: %q", got)
	}
}

func TestSubscriptionAttributeIndex(t *testing.T) {
	// A real CCCD write (RX opcode 0x12, 2-byte handle, 2-byte attribute,
	// 2-byte value) is 13 bytes of ATT payload: 4 (ACL/L2CAP headers already
	// stripped by the mk() helper below leaves handle+flags+len+opcode+attr+
	// value). The attribute must be read from the correct offset, not from
	// bytes that belong to the CCCD value or don't exist in a short frame.
	d := linkObserver{peer: [6]byte{6, 5, 4, 3, 2, 1}, handle: 0x40, tracked: true}
	mk := func(kind byte, data ...byte) []byte {
		return append([]byte{kind, 0, 0, 0, byte(len(data)), 0}, data...)
	}
	// flags(2) acl_len(2)=9 l2cap_len(2)=5 cid(2)=4 opcode(1)=0x12 attr(2)=0x0008 value(2)=0x0001
	write := mk(5, 0x40, 0x20, 9, 0, 5, 0, 4, 0, 0x12, 0x08, 0x00, 0x01, 0x00)
	got := d.accept(write)
	if got != "ATC_SUB_WRITE handle=0x0040 attr=0x0008" {
		t.Fatalf("subscription attribute misread: %q", got)
	}
}

// The SMP Pairing Request carries the peer's public negotiation parameters.
// Without them the log cannot distinguish "the peer rejected our capability"
// from "the peer accepted the exchange and gave up later", so the SMP line
// must expose them. They are public negotiation fields, never key material.
func TestSMPPairingRequestParameters(t *testing.T) {
	const handle = 0x0040
	d := linkObserver{peer: [6]byte{6, 5, 4, 3, 2, 1}, handle: handle, tracked: true}
	mk := func(kind byte, data ...byte) []byte {
		return append([]byte{kind, 0, 0, 0, byte(len(data)), 0}, data...)
	}
	// flags=0x2040 acl_len=11 l2cap_len=7 cid=6, then opcode 0x01 io_cap
	// KeyboardOnly(2) oob 0 auth_req 0x2d (bonding|mitm|sc|keypress) key size
	// 16, init/resp key distribution 0x07.
	req := mk(5, 0x40, 0x20, 11, 0, 7, 0, 6, 0, 0x01, 0x02, 0x00, 0x2d, 0x10, 0x07, 0x07)
	got := d.accept(req)
	want := "SMP direction=RX handle=0x0040 opcode=0x01 PAIRING_REQUEST " +
		"io_cap=KeyboardOnly oob=0 auth_req=0x2d bonding=1 mitm=1 sc=1 key_size=16"
	if got != want {
		t.Fatalf("pairing request metadata = %q, want %q", got, want)
	}
	// Pairing Failed only carries the reason: 0x05 Pairing Not Supported.
	fail := mk(5, 0x40, 0x20, 6, 0, 2, 0, 6, 0, 0x05, 0x05)
	if got, want := d.accept(fail), "SMP direction=RX handle=0x0040 opcode=0x05 PAIRING_FAILED reason=0x05"; got != want {
		t.Fatalf("pairing failed metadata = %q, want %q", got, want)
	}
	// A truncated Pairing Request must not panic or invent fields.
	short := mk(5, 0x40, 0x20, 6, 0, 2, 0, 6, 0, 0x01, 0x03)
	if got, want := d.accept(short), "SMP direction=RX handle=0x0040 opcode=0x01 PAIRING_REQUEST"; got != want {
		t.Fatalf("truncated request metadata = %q, want %q", got, want)
	}
}

func TestSnapshotReturnsCoherentLinkState(t *testing.T) {
	d := linkObserver{peer: [6]byte{6, 5, 4, 3, 2, 1}}
	connect := []byte{3, 0, 0, 0, 20, 0, 0x3e, 19, 1, 0, 0x40, 0, 1, 0, 6, 5, 4, 3, 2, 1, 0, 0, 0, 0, 0, 0}
	d.accept(connect)
	s := d.snapshot()
	if !s.tracked || s.handle != 0x40 || s.generation != 1 {
		t.Fatalf("unexpected connected snapshot: %+v", s)
	}
	disconnect := []byte{3, 0, 0, 0, 6, 0, 5, 4, 0, 0x40, 0, 0x13}
	d.accept(disconnect)
	s = d.snapshot()
	if s.tracked || s.handle != 0x40 || s.generation != 1 {
		t.Fatalf("unexpected disconnected snapshot: %+v", s)
	}
}

func TestConcurrentAcceptAndSnapshot(t *testing.T) {
	d := linkObserver{peer: [6]byte{6, 5, 4, 3, 2, 1}}
	connect := []byte{3, 0, 0, 0, 20, 0, 0x3e, 19, 1, 0, 0x40, 0, 1, 0, 6, 5, 4, 3, 2, 1, 0, 0, 0, 0, 0, 0}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 5000; i++ {
			d.accept(connect)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 5000; i++ {
			_ = d.snapshot()
		}
	}()
	wg.Wait()
}

func TestLinkOKRequiresSameLiveSubscribedGeneration(t *testing.T) {
	live := linkState{handle: 0x40, tracked: true, generation: 7, monitorOK: true}
	if !linkOK(live, 7, true) {
		t.Fatal("current subscribed connection must be allowed")
	}
	for _, tc := range []struct {
		name  string
		state linkState
		gen   uint64
		sub   bool
	}{
		{"stale generation", live, 6, true},
		{"no subscription", live, 7, false},
		{"monitor dead", linkState{handle: 0x40, tracked: true, generation: 7, monitorOK: false}, 7, true},
		{"disconnected", linkState{handle: 0x40, tracked: false, generation: 7, monitorOK: true}, 7, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if linkOK(tc.state, tc.gen, tc.sub) {
				t.Fatal("unsafe state was allowed")
			}
		})
	}
}

func TestGenerationIncrementsOnEachConnect(t *testing.T) {
	d := linkObserver{peer: [6]byte{6, 5, 4, 3, 2, 1}}
	mk := func(op byte, payload ...byte) []byte {
		return append([]byte{op, 0, 0, 0, byte(len(payload)), 0}, payload...)
	}
	connect := mk(3, 0x3e, 19, 1, 0, 0x40, 0, 1, 0, 6, 5, 4, 3, 2, 1, 0, 0, 0, 0, 0, 0)
	d.accept(connect)
	first := d.generation.Load()
	if first == 0 {
		t.Fatalf("generation did not advance on first connect")
	}
	disconnect := mk(3, 5, 4, 0, 0x40, 0, 0x13)
	d.accept(disconnect)
	if d.tracked {
		t.Fatalf("tracked must clear on disconnect")
	}
	d.accept(connect)
	if d.generation.Load() == first {
		t.Fatalf("generation did not advance on reconnect: stale subscriptions from the first connection would be trusted")
	}
}
