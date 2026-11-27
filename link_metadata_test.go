package main

import (
	"strings"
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
