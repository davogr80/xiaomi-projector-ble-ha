package main

import (
	"crypto/sha256"
	"fmt"
	"sort"
	"strings"
)

// gattNode describes one exported attribute of the HID peripheral. The list
// built by hidProfileNodes is the single source of truth for the daemon's GATT
// tree, so its content and ordering can be tested without Bluetooth.
//
// Note: Go's encoding of the ObjectManager map iterates map keys in random
// order (godbus v5.2.0 encoder.go, case reflect.Map -> v.MapKeys()). BlueZ
// registers services/characteristics in the order the objects arrive
// (src/gatt-database.c proxy_added_cb -> queue_push_tail, then register_service
// / register_characteristic / register_descriptor). This builder therefore
// fixes the *content* and the intended order, but it cannot by itself
// guarantee identical attribute handles across process restarts. Use
// layoutFingerprint() to record the handles BlueZ actually assigned.
type gattNode struct {
	Path  string
	Kind  string // service, characteristic, descriptor
	UUID  string
	Flags []string
}

const (
	kindService        = "service"
	kindCharacteristic = "characteristic"
	kindDescriptor     = "descriptor"
)

// HID report map copied byte-for-byte from the configuration that reached
// HOGP_SUBSCRIBED and delivered keys on the real projector. It declares two
// reports (keyboard ID 1 and consumer ID 0xF1) although only report ID 1 has a
// Report characteristic; see docs/daemon.md.
var verifiedReportMap = []byte{
	5, 1, 9, 6, 161, 1, 133, 1, 5, 7, 25, 224, 41, 231, 21, 0, 37, 1, 117, 1, 149, 8, 129, 2, 149, 1, 117, 8, 129, 1, 149, 5, 117, 1, 5, 8, 25, 1, 41, 5, 145, 2, 149, 1, 117, 3, 145, 1, 149, 6, 117, 8, 21, 40, 37, 254, 5, 7, 25, 40, 41, 254, 129, 0, 5, 12, 9, 1, 161, 1, 133, 241, 21, 0, 37, 1, 117, 1, 149, 24, 9, 181, 9, 182, 9, 183, 9, 205, 9, 226, 9, 229, 9, 231, 9, 233, 9, 234, 10, 82, 1, 10, 83, 1, 10, 84, 1, 10, 85, 1, 10, 131, 1, 10, 138, 1, 10, 146, 1, 10, 148, 1, 10, 33, 2, 10, 35, 2, 10, 36, 2, 10, 37, 2, 10, 38, 2, 10, 39, 2, 10, 42, 2, 129, 2, 192, 192,
}

// hidInfoValue is bcdHID 1.11, bcountryCode 0, flags 0x02 (normally
// connectable). It matches the value used in the physical trials.
var hidInfoValue = []byte{0x11, 1, 0, 2}

// hidProfileNodes returns the attribute tree. With extra=false it reproduces
// exactly the tree that was physically verified. With extra=true it adds HID
// Control Point (2A4C) and Protocol Mode (2A4E), which the HID Service
// specification lists as mandatory but whose effect on this Android host is
// not demonstrated; they are opt-in for a separate trial.
func hidProfileNodes(extra bool) []gattNode {
	nodes := []gattNode{
		{Path: "/hogpd/hid", Kind: kindService, UUID: "1812"},
		{Path: "/hogpd/hid/map", Kind: kindCharacteristic, UUID: "2a4b", Flags: []string{"read"}},
		{Path: "/hogpd/hid/info", Kind: kindCharacteristic, UUID: "2a4a", Flags: []string{"read"}},
		{Path: "/hogpd/hid/report", Kind: kindCharacteristic, UUID: "2a4d", Flags: []string{"read", "notify"}},
		{Path: "/hogpd/hid/report/ref", Kind: kindDescriptor, UUID: "2908", Flags: []string{"read"}},
	}
	if extra {
		nodes = append(nodes,
			gattNode{Path: "/hogpd/hid/control", Kind: kindCharacteristic, UUID: "2a4c", Flags: []string{"write-without-response"}},
			gattNode{Path: "/hogpd/hid/protocol", Kind: kindCharacteristic, UUID: "2a4e", Flags: []string{"read", "write-without-response"}},
		)
	}
	nodes = append(nodes,
		gattNode{Path: "/hogpd/dis", Kind: kindService, UUID: "180a"},
		gattNode{Path: "/hogpd/dis/pnp", Kind: kindCharacteristic, UUID: "2a50", Flags: []string{"read"}},
	)
	return nodes
}

// nodeByPath returns the node for an object path, if it belongs to the tree.
func nodeByPath(nodes []gattNode, path string) (gattNode, bool) {
	for _, n := range nodes {
		if n.Path == path {
			return n, true
		}
	}
	return gattNode{}, false
}

// layoutFingerprint summarizes the object path -> attribute handle assignment
// reported by BlueZ. Entries are sorted by path, so the result does not depend
// on map iteration order. Two runs with permuted handles produce different
// fingerprints; that difference is the observable for the open question about
// Android's cached GATT layout.
func layoutFingerprint(handles map[string]uint16) string {
	paths := make([]string, 0, len(handles))
	for p := range handles {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var b strings.Builder
	for _, p := range paths {
		fmt.Fprintf(&b, "%s=0x%04x;", p, handles[p])
	}
	sum := sha256.Sum256([]byte(b.String()))
	return fmt.Sprintf("%x", sum[:8])
}

// reportMapSlices returns the report map as a copy so callers cannot mutate
// the package-level value.
func reportMapValue() []byte {
	out := make([]byte, len(verifiedReportMap))
	copy(out, verifiedReportMap)
	return out
}

// withBattery appends Battery Service (180F) with Battery Level (2A19). The
// original Xiaomi remote exposes it and the projector shows its battery icon;
// the Pi did not (0.4.8).
func withBattery(nodes []gattNode) []gattNode {
	return append(nodes,
		gattNode{Path: "/hogpd/bas", Kind: kindService, UUID: "180f"},
		gattNode{Path: "/hogpd/bas/level", Kind: kindCharacteristic, UUID: "2a19", Flags: []string{"read", "notify"}},
	)
}
