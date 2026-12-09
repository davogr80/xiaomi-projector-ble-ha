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

// verifiedKeys lists HID usages with physical evidence in the project log.
// Power is a toggle: callers must confirm the projector is awake before use.
var verifiedKeys = []keySpec{
	{Name: "power", Usage: 0x66, Hold: defaultKeyHold},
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
