package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// Observability windows. They are constants (not flags) so the behaviour is
// identical in tests and in the field; values are documented in
// docs/daemon.md §7.10.
const (
	// rebondWindow is how far back received SMP Pairing Request / Pairing
	// Failed events are counted for peer_rebond_suspected.
	rebondWindow = 60 * time.Second
	// stormShortLink is the duration below which a link counts as a failed
	// reconnect attempt.
	stormShortLink = 2 * time.Second
	// stormWindow is how many consecutive short links trigger the pause.
	stormWindow = 3
	// stormCooldown is how long advertising stays off after such a storm.
	stormCooldown = 30 * time.Second
)

const smpCID = 6

func modeObservesHCI(mode string) bool {
	switch mode {
	case "pair", "observe", "pair-power", "keys", "pair-keys":
		return true
	default:
		return false
	}
}

// linkState is an immutable, coherent view of the observed connection.
type linkState struct {
	encrypted  bool
	handle     uint16
	tracked    bool
	generation uint64
	monitorOK  bool
}

func linkOK(s linkState, subGen uint64, subscribed bool) bool {
	return subscribed && s.monitorOK && s.tracked && s.generation == subGen
}

// The HCI monitor channel also carries authentication packets. Return only
// metadata for connection and disconnection events associated with this peer.
//
// generation increments on every new CONNECTED event for this peer. A
// subscription (or any other link-scoped fact) captured under one
// generation must never be trusted after the generation has moved on: that
// stale-trust bug let a Power press fire into a connection nobody was
// listening to anymore (reason 0x08 twice during the pre-send wait, then
// POWER_SIGNAL_EMITTED regardless).
type linkObserver struct {
	encrypted              bool
	mu                     sync.Mutex
	peer                   [6]byte
	handle                 uint16
	tracked                bool
	generation             atomic.Uint64
	monitorFailed          atomic.Bool
	reportOtherConnections bool

	// leConnAttempts counts LE Connection Complete events (any peer, success or
	// failure) seen in this process. In the pair window it is the only proof
	// that Android reached the controller at all.
	leConnAttempts uint64

	// Reconnect-storm bookkeeping, guarded by mu. durations holds the last
	// stormWindow completed link lifetimes in chronological order.
	connectAt time.Time
	connected bool
	durations []time.Duration
	lastEnd   time.Time

	// SMP observability, guarded by mu. smpEvents holds the timestamps of
	// received Pairing Request / Pairing Failed messages since the last
	// successful subscription (see noteSubscribed).
	smpRequests uint64
	smpFailures uint64
	smpEvents   []time.Time
}

// obsReport is the coherent observability view exposed by /state.
type obsReport struct {
	generation  uint64
	smpRequests uint64
	smpFailures uint64
	recentSMP   int
	storm       bool
}

func (d *linkObserver) noteConnectedLocked(at time.Time) {
	d.connectAt = at
	d.connected = true
}

func (d *linkObserver) noteDisconnectedLocked(at time.Time) {
	if !d.connected {
		return
	}
	dur := at.Sub(d.connectAt)
	if dur < 0 {
		dur = 0
	}
	d.durations = append(d.durations, dur)
	if len(d.durations) > stormWindow {
		d.durations = d.durations[len(d.durations)-stormWindow:]
	}
	d.lastEnd = at
	d.connected = false
}

func (d *linkObserver) noteSMPLocked(op byte, at time.Time) {
	switch op {
	case 0x01:
		d.smpRequests++
	case 0x05:
		d.smpFailures++
	default:
		return
	}
	d.smpEvents = append(d.smpEvents, at)
}

// noteConnected/noteDisconnected/noteSMP are the locking entry points used by
// tests; accept calls the *Locked variants because it already holds the mutex.
func (d *linkObserver) noteConnected(at time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.noteConnectedLocked(at)
}

func (d *linkObserver) noteDisconnected(at time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.noteDisconnectedLocked(at)
}

func (d *linkObserver) noteSMP(op byte, at time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.noteSMPLocked(op, at)
}

// noteSubscribed clears the SMP window: a completed subscription means the
// peer got past pairing, so earlier retries are no longer evidence of a
// rebond loop. Counters are cumulative and never reset.
func (d *linkObserver) noteSubscribed() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.smpEvents = nil
}

// clearStorm discards the recent short-link history. Call this right after a
// deliberate action that invalidates it as evidence against what comes next
// (automatic bond removal + a fresh commission window): the short-lived
// links that triggered the storm were about the OLD bond, and must not also
// veto advertising for the NEW identity being established.
func (d *linkObserver) clearStorm() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.durations = nil
}

// observability prunes the SMP window and evaluates the storm condition.
// It never changes connection state.
func (d *linkObserver) observability(now time.Time) obsReport {
	d.mu.Lock()
	defer d.mu.Unlock()
	cut := now.Add(-rebondWindow)
	kept := d.smpEvents[:0]
	for _, at := range d.smpEvents {
		if at.After(cut) {
			kept = append(kept, at)
		}
	}
	d.smpEvents = kept
	storm := len(d.durations) >= stormWindow && now.Sub(d.lastEnd) < stormCooldown
	for _, dur := range d.durations {
		if dur >= stormShortLink {
			storm = false
		}
	}
	return obsReport{
		generation:  d.generation.Load(),
		smpRequests: d.smpRequests,
		smpFailures: d.smpFailures,
		recentSMP:   len(kept),
		storm:       storm,
	}
}

func (d *linkObserver) snapshot() linkState {
	d.mu.Lock()
	defer d.mu.Unlock()
	return linkState{encrypted: d.encrypted, handle: d.handle, tracked: d.tracked, generation: d.generation.Load(), monitorOK: !d.monitorFailed.Load()}
}

// connectionAttempts reports how many LE Connection Complete events (any peer,
// success or failure) this process has seen. It is only meaningful while the
// monitor is alive; use connectionAttemptsState when zero must be distinguished
// from "not observed".
func (d *linkObserver) connectionAttempts() uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.leConnAttempts
}

// connectionAttemptsState reports the counter and whether the HCI monitor was
// still healthy when it was read. A failed monitor makes the count unknown, not
// zero: absence of an event is not evidence that no connection happened.
func (d *linkObserver) connectionAttemptsState() (uint64, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.leConnAttempts, !d.monitorFailed.Load()
}

// pairHeartbeatLine renders the periodic report of the pair window. A zero
// count after the advertisement is up is the field proof that the peer aborted
// the bond before reaching the controller, which no Pi-side change can cause
// or fix; it is printed instead of being inferred from silence.
func pairHeartbeatLine(elapsed time.Duration, attempts uint64) string {
	return pairHeartbeatLineState(elapsed, attempts, true)
}

// pairHeartbeatLineState is pairHeartbeatLine for a known or unknown counter.
// `le_connections=unknown` is emitted when the HCI monitor failed: printing
// zero there would fabricate evidence.
func pairHeartbeatLineState(elapsed time.Duration, attempts uint64, known bool) string {
	if !known {
		return fmt.Sprintf("PAIR_WINDOW elapsed_s=%d le_connections=unknown LE_COUNT_UNOBSERVED", int(elapsed/time.Second))
	}
	line := fmt.Sprintf("PAIR_WINDOW elapsed_s=%d le_connections=%d", int(elapsed/time.Second), attempts)
	if attempts == 0 {
		line += " NO_LE_ACTIVITY"
	}
	return line
}

// pairFinalLine is the closing report of the pair window. Unlike the periodic
// heartbeat it always prints (also on timeout or signal), so the field log ends
// with an explicit count or an explicit unknown instead of relying on silence.
func pairFinalLine(elapsed time.Duration, attempts uint64, known bool) string {
	if !known {
		return fmt.Sprintf("PAIR_WINDOW_FINAL elapsed_s=%d le_connections=unknown LE_COUNT_UNOBSERVED", int(elapsed/time.Second))
	}
	line := fmt.Sprintf("PAIR_WINDOW_FINAL elapsed_s=%d le_connections=%d", int(elapsed/time.Second), attempts)
	if attempts == 0 {
		line += " NO_LE_ACTIVITY"
	}
	return line
}

func (d *linkObserver) accept(b []byte) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(b) < 6 || binary.LittleEndian.Uint16(b[2:4]) != 0 || int(binary.LittleEndian.Uint16(b[4:6])) != len(b)-6 {
		return ""
	}
	p := b[6:]
	kind := binary.LittleEndian.Uint16(b[:2])
	switch kind {
	case 4, 5:
		// Only the first fragment of plain ATT (fixed CID 4) for the tracked link.
		// Client writes (RX opcode 0x12) are logged as a subscription attempt at
		// the ATT layer, but this raw sniff is NOT a trustworthy subscription
		// signal on its own (wrong handle validation, survives disconnects) —
		// the only decision-grade source is BlueZ's own StartNotify/StopNotify
		// call on the GATT characteristic (see arrowReport in main_pair_power.go).
		if !d.tracked || len(p) < 9 || int(binary.LittleEndian.Uint16(p[2:4])) != len(p)-4 {
			return ""
		}
		if kind == 5 && p[8] == 0x12 && len(p) >= 11 {
			return fmt.Sprintf("ATC_SUB_WRITE handle=0x%04x attr=0x%04x", d.handle, binary.LittleEndian.Uint16(p[9:11]))
		}
		flags := binary.LittleEndian.Uint16(p[:2])
		if binary.LittleEndian.Uint16(p[6:8]) == smpCID {
			// SMP (fixed CID 6). Only messages received from the peer (kind 5
			// is RX, same convention as ATT below) on the tracked handle count.
			// Payload is never logged; only the opcode class.
			if kind != 5 || flags&0x0fff != d.handle || flags&0x3000 == 0x1000 {
				return ""
			}
			switch p[8] {
			case 0x01:
				d.noteSMPLocked(0x01, time.Now())
				return fmt.Sprintf("SMP direction=RX handle=0x%04x opcode=0x01 PAIRING_REQUEST%s", d.handle, smpPairingRequestFields(p[8:]))
			case 0x05:
				d.noteSMPLocked(0x05, time.Now())
				return fmt.Sprintf("SMP direction=RX handle=0x%04x opcode=0x05 PAIRING_FAILED%s", d.handle, smpPairingFailedReason(p[8:]))
			}
			return ""
		}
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
		// HCI Encryption Change v1/v2: bind the result to this peer and handle.
		if ((len(p) == 6 && p[0] == 8 && p[1] == 4) || (len(p) == 7 && p[0] == 0x59 && p[1] == 5)) && d.tracked && binary.LittleEndian.Uint16(p[3:5]) == d.handle {
			d.encrypted = p[2] == 0 && p[5] == 1
			return fmt.Sprintf("ENCRYPTED enabled=%v", d.encrypted)
		}
		if len(p) >= 14 && p[0] == 0x3e && (p[2] == 1 || p[2] == 10 || p[2] == 0x29) {
			d.leConnAttempts++
			handle := binary.LittleEndian.Uint16(p[4:6])
			if p[3] != 0 {
				if d.reportOtherConnections {
					return fmt.Sprintf("LE_CONNECTION_FAILED status=0x%02x", p[3])
				}
				return ""
			}
			if bytes.Equal(p[8:14], d.peer[:]) {
				d.handle = handle
				d.tracked = true
				d.encrypted = false
				d.generation.Add(1)
				d.noteConnectedLocked(time.Now())
				return fmt.Sprintf("CONNECTED handle=0x%04x", handle)
			}
			if d.tracked && handle == d.handle {
				d.tracked = false
			}
			if d.reportOtherConnections {
				return fmt.Sprintf("CONNECTED_OTHER address_type=%d", p[7])
			}
		}
		if len(p) == 6 && p[0] == 5 && p[1] == 4 && p[2] == 0 && d.tracked && binary.LittleEndian.Uint16(p[3:5]) == d.handle {
			d.tracked = false
			d.noteDisconnectedLocked(time.Now())
			return fmt.Sprintf("DISCONNECTED handle=0x%04x reason=0x%02x", d.handle, p[5])
		}
	}
	return ""
}

// smpIOCapabilityName maps the SMP IO Capability byte the peer announces.
// The value decides which association model SMP can select, so it has to be
// readable in the field log (0x02 KeyboardOnly with MITM is exactly the
// combination the projector has to accept or reject).
func smpIOCapabilityName(v byte) string {
	switch v {
	case 0x00:
		return "DisplayOnly"
	case 0x01:
		return "DisplayYesNo"
	case 0x02:
		return "KeyboardOnly"
	case 0x03:
		return "NoInputNoOutput"
	case 0x04:
		return "KeyboardDisplay"
	}
	return fmt.Sprintf("0x%02x", v)
}

// smpPairingRequestFields summarises the public SMP Pairing Request
// parameters: opcode(1) io_capability(1) oob(1) auth_req(1) max_key_size(1)
// initiator_key_distribution(1) responder_key_distribution(1). Only the
// negotiation fields are printed; no key material is ever derived from them.
// A truncated PDU yields nothing rather than invented values.
func smpPairingRequestFields(pdu []byte) string {
	if len(pdu) < 7 {
		return ""
	}
	ioCap, oob, authReq, keySize := pdu[1], pdu[2], pdu[3], pdu[4]
	return fmt.Sprintf(" io_cap=%s oob=%d auth_req=0x%02x bonding=%d mitm=%d sc=%d key_size=%d",
		smpIOCapabilityName(ioCap), oob, authReq,
		authReq&0x01, (authReq>>2)&0x01, (authReq>>3)&0x01, keySize)
}

// smpPairingFailedReason exposes the SMP reason byte of a Pairing Failed PDU.
// Without it the log cannot tell "Pairing Not Supported" (0x05) from an
// authentication or confirmation failure.
func smpPairingFailedReason(pdu []byte) string {
	if len(pdu) < 2 {
		return ""
	}
	return fmt.Sprintf(" reason=0x%02x", pdu[1])
}
