package main

// Pure helpers of the BLE wake add-on, kept free of build tags so they unit-test on any host.
// The Linux-only side (raw HCI socket, advertiser lifecycle) stays in wake.go; the image build
// compiles both files into /wake (see Dockerfile).

import (
	"fmt"
	"strconv"
	"strings"
)

func reverseMAC(mac string) ([]byte, error) {
	fields := strings.Split(strings.ToLower(strings.TrimSpace(mac)), ":")
	if len(fields) != 6 {
		return nil, fmt.Errorf("reverse address expects six octets, got %d", len(fields))
	}
	out := make([]byte, 6)
	for i, field := range fields {
		b, err := strconv.ParseUint(field, 16, 8)
		if err != nil {
			return nil, fmt.Errorf("octet %d: %w", len(fields)-i, err) // most significant first
		}
		out[5-i] = byte(b)
	}
	return out, nil
}

// hciEventStatus extracts a controller return code from one event frame read off the raw HCI
// socket while waiting for command completions. Two layouts are identified and only they gate a
// verdict; anything else is treated as unknown so an unfamiliar controller encoding degrades to
// the historical "frame printed, operation proceeds" behavior instead of a false rejection.
//
//   - Command Status (0x03): parameters begin with the return-code byte, followed by the echoed
//     opcode and optional data.
//   - Command Complete (0x04): specific-completion frames carry the same leading status byte,
//     followed by command-specific data (for Write BD_ADDR, the accepted address).
func hciEventStatus(frame []byte) (int, bool) {
	if len(frame) < 3 {
		return 0, false
	}
	switch frame[0] {
	case 0x03, 0x04:
		return int(frame[2]), true
	default:
		return 0, false
	}
}

// devIndexFromEnv parses XIAOMI_WAKE_DEV_IDX: empty or absent means default controller 0; bare
// numbers ("1") select that index directly; names like "hci1" or "hci 1" are accepted too so the
// option reads naturally next to original_mac/remote_mac. Malformed values fail closed so a typo
// cannot spoof an address on some other adapter behind the host's back.
func devIndexFromEnv(raw string) (int, error) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return 0, nil
	}
	for _, p := range []string{"hci", ""} {
		t := strings.TrimSpace(strings.TrimPrefix(s, p))
		n, err := strconv.Atoi(t)
		if err != nil {
			continue
		}
		if n < 0 || n > 63 { // HCI devices never exceed 64 slots in practice; keep it bounded anyway
			return 0, fmt.Errorf("device index %d out of range [0,63]", n)
		}
		return n, nil
	}
	return 0, fmt.Errorf("invalid device index %q", raw)
}
