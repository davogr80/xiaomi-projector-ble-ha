package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"sync/atomic"
)

// The HCI monitor channel also carries authentication packets. Return only
// metadata for connection and disconnection events associated with this peer.
type linkObserver struct {
	peer       [6]byte
	handle     uint16
	tracked    bool
	subscribed atomic.Bool
}

func (d *linkObserver) accept(b []byte) string {
	if len(b) < 6 || binary.LittleEndian.Uint16(b[2:4]) != 0 || int(binary.LittleEndian.Uint16(b[4:6])) != len(b)-6 {
		return ""
	}
	p := b[6:]
	kind := binary.LittleEndian.Uint16(b[:2])
	switch kind {
	case 4, 5:
		// Only the first fragment of plain ATT (fixed CID 4) for the tracked link.
		// Client writes (RX opcode 0x12) are a subscription attempt at the ATT layer.
		if !d.tracked || len(p) < 9 || int(binary.LittleEndian.Uint16(p[2:4])) != len(p)-4 {
			return ""
		}
		if kind == 5 && p[8] == 0x12 && len(p) >= 17 {
			d.subscribed.Store(true)
			return fmt.Sprintf("ATC_SUB_WRITE handle=0x%04x attr=0x%04x", d.handle, binary.LittleEndian.Uint16(p[15:17]))
		}
		flags := binary.LittleEndian.Uint16(p[:2])
		if flags&0x0fff != d.handle || flags&0xc000 != 0 || flags&0x3000 == 0x1000 || binary.LittleEndian.Uint16(p[6:8]) != 4 {
			return ""
		}
		n := int(binary.LittleEndian.Uint16(p[4:6]))
		if n < len(p)-8 || (n > len(p)-8 && flags&0x3000 == 0x3000) {
			return ""
		}
		switch p[8] {
		case 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 22, 23, 24, 25, 29, 30, 32, 33:
			direction := "TX"
			if kind == 5 {
				direction = "RX"
			}
			return fmt.Sprintf("ATT direction=%s handle=0x%04x opcode=0x%02x", direction, d.handle, p[8])
		}
	case 16:
		// Management Disconnect: socket cookie + opcode + typed peer address.
		if len(p) == 13 && binary.LittleEndian.Uint16(p[4:6]) == 0x0014 && (p[12] == 1 || p[12] == 2) && bytes.Equal(p[6:12], d.peer[:]) {
			return fmt.Sprintf("MGMT_DISCONNECT cookie=0x%08x", binary.LittleEndian.Uint32(p[:4]))
		}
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
