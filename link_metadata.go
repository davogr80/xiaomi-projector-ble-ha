package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
)

// The HCI monitor channel also carries authentication packets. Return only
// metadata for connection and disconnection events associated with this peer.
type linkObserver struct {
	peer    [6]byte
	handle  uint16
	tracked bool
}

func (d *linkObserver) accept(b []byte) string {
	if len(b) < 6 || binary.LittleEndian.Uint16(b[2:4]) != 0 || int(binary.LittleEndian.Uint16(b[4:6])) != len(b)-6 {
		return ""
	}
	p := b[6:]
	switch binary.LittleEndian.Uint16(b[:2]) {
	case 2:
		if len(p) == 6 && binary.LittleEndian.Uint16(p[:2]) == 0x0406 && p[2] == 3 && d.tracked && binary.LittleEndian.Uint16(p[3:5]) == d.handle {
			return fmt.Sprintf("LOCAL_DISCONNECT_COMMAND handle=0x%04x reason=0x%02x", d.handle, p[5])
		}
	case 3:
		if len(p) >= 14 && p[0] == 0x3e && (p[2] == 1 || p[2] == 10 || p[2] == 0x29) && p[3] == 0 {
			handle := binary.LittleEndian.Uint16(p[4:6])
			if bytes.Equal(p[8:14], d.peer[:]) {
				d.handle = handle
				d.tracked = true
				return fmt.Sprintf("CONNECTED handle=0x%04x", handle)
			}
			if d.tracked && handle == d.handle {
				d.tracked = false
			}
		}
		if len(p) == 6 && p[0] == 5 && p[1] == 4 && p[2] == 0 && d.tracked && binary.LittleEndian.Uint16(p[3:5]) == d.handle {
			d.tracked = false
			return fmt.Sprintf("DISCONNECTED handle=0x%04x reason=0x%02x", d.handle, p[5])
		}
	}
	return ""
}
