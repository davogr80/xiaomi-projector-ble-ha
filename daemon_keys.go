package main

import "time"

// keySpec is a HID keyboard-page usage that was confirmed on the real
// projector. Names are the only values the local API accepts.
type keySpec struct {
	Name string
	// Usage is the HID usage ID inside keyboard report ID 1.
	Usage byte
	// Hold is how long the key stays pressed before the release report.
	Hold time.Duration
}

const defaultKeyHold = 200 * time.Millisecond
const menuKeyHold = 1500 * time.Millisecond

// verifiedKeys lists only keys with physical evidence in the project log:
// arrows, Enter, Volume +/-, Menu (HID 0x65 -> KEY_COMPOSE) and Power. Power is
// deliberately absent from the API: switching a toggle blind is unsafe and
// this deliverable must fail closed instead of pressing it.
var verifiedKeys = []keySpec{
	{Name: "right", Usage: 0x4f, Hold: defaultKeyHold},
	{Name: "left", Usage: 0x50, Hold: defaultKeyHold},
	{Name: "down", Usage: 0x51, Hold: defaultKeyHold},
	{Name: "up", Usage: 0x52, Hold: defaultKeyHold},
	{Name: "select", Usage: 0x28, Hold: defaultKeyHold},
	{Name: "volume_up", Usage: 0x80, Hold: defaultKeyHold},
	{Name: "volume_down", Usage: 0x81, Hold: defaultKeyHold},
	{Name: "menu", Usage: 0x65, Hold: menuKeyHold},
}

func lookupKey(name string) (keySpec, bool) {
	for _, k := range verifiedKeys {
		if k.Name == name {
			return k, true
		}
	}
	return keySpec{}, false
}

// powerRequested lets the API answer a Power attempt with an explicit refusal
// instead of a generic unknown-key error.
func powerRequested(name string) bool { return name == "power" }
