package main

// Native Go ADB client: replaces the android-tools `adb` CLI binary that
// proved unreliable in this add-on's Alpine container (verified in the field
// 2026-11-29 — the handshake hung ~5s regardless of whether the local adb
// server was pre-started; see docs/field-notes.md §8). HA Core's own
// androidtv integration talks ADB with a pure Python implementation (no
// native binary, no local server) and never had this problem, which is the
// evidence this file acts on: reimplement the same wire protocol directly in
// Go, with no subprocess and no local adb server to desync.
//
// Protocol: https://android.googlesource.com/platform/system/core/+/master/adb/protocol.txt
// CNXN (connect) -> AUTH (TOKEN/SIGNATURE) -> CNXN (authenticated) -> OPEN
// "shell:<cmd>" -> OKAY (stream accepted) -> WRTE* (stdout chunks, each ACKed
// with OKAY) -> CLSE (stream closed). One fresh TCP connection per shell call;
// there is no persistent local server to go stale between calls.

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	adbCmdCnxn = 0x4e584e43
	adbCmdOpen = 0x4e45504f
	adbCmdOkay = 0x59414b4f
	adbCmdClse = 0x45534c43
	adbCmdWrte = 0x45545257
	adbCmdAuth = 0x48545541

	authToken     = 1
	authSignature = 2

	adbMaxData = 256 * 1024
)

// adbChecksum is ADB's own "data_crc32" field: a plain byte sum, not a real
// CRC32. Older adbd builds (this MiProjLAS2 is Android 6.0.1) still verify
// it, so it must be correct even though modern adb skips the check.
func adbChecksum(data []byte) uint32 {
	var sum uint32
	for _, b := range data {
		sum += uint32(b)
	}
	return sum
}

func writeADBMsg(w net.Conn, cmd, arg0, arg1 uint32, data []byte) error {
	hdr := make([]byte, 24)
	le := binary.LittleEndian
	le.PutUint32(hdr[0:], cmd)
	le.PutUint32(hdr[4:], arg0)
	le.PutUint32(hdr[8:], arg1)
	le.PutUint32(hdr[12:], uint32(len(data)))
	le.PutUint32(hdr[16:], adbChecksum(data))
	le.PutUint32(hdr[20:], cmd^0xFFFFFFFF)
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	if len(data) > 0 {
		if _, err := w.Write(data); err != nil {
			return err
		}
	}
	return nil
}

type adbMsg struct {
	cmd, arg0, arg1 uint32
	data            []byte
}

func readADBMsg(r net.Conn) (*adbMsg, error) {
	hdr := make([]byte, 24)
	if _, err := io.ReadFull(r, hdr); err != nil {
		return nil, err
	}
	le := binary.LittleEndian
	m := &adbMsg{cmd: le.Uint32(hdr[0:]), arg0: le.Uint32(hdr[4:]), arg1: le.Uint32(hdr[8:])}
	n := le.Uint32(hdr[12:])
	if n > 0 {
		if n > 4*adbMaxData {
			return nil, fmt.Errorf("adb: oversized frame (%d bytes)", n)
		}
		m.data = make([]byte, n)
		if _, err := io.ReadFull(r, m.data); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// loadADBKey reads the already-authorized private key the add-on has used
// via the old CLI path (run.sh sets HOME=/data; the client persists its key
// under /data/.android/adbkey, 0600, created on first use). No key is ever
// generated here: an unrecognized key would need a fresh on-screen
// authorization tap, which this path cannot do, so a missing key is a clear
// error instead of a silent new-identity attempt.
func loadADBKey() (*rsa.PrivateKey, error) {
	home := os.Getenv("HOME")
	if home == "" {
		home = "/data"
	}
	raw, err := os.ReadFile(filepath.Join(home, ".android", "adbkey"))
	if err != nil {
		return nil, fmt.Errorf("adb key unavailable: %w", err)
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, fmt.Errorf("adb key is not valid PEM")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("adb key: %w", err)
	}
	rk, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("adb key is not RSA")
	}
	return rk, nil
}

// adbHandshake performs CNXN+AUTH. crypto.SHA1 is passed deliberately with
// the raw 20-byte challenge as "hashed": ADB's auth signature is a bare
// RSA-SIGN(PKCS#1 v1.5) over that token treated as if it were already a
// SHA1 digest, which is exactly what Go's SignPKCS1v15 produces when told
// the hash is SHA1 (it prepends the matching ASN.1 DigestInfo prefix) — the
// same trick every other ADB client reimplementation relies on.
func adbHandshake(conn net.Conn, key *rsa.PrivateKey) error {
	if err := writeADBMsg(conn, adbCmdCnxn, 0x01000000, adbMaxData, []byte("host::\x00")); err != nil {
		return err
	}
	for attempt := 0; attempt < 3; attempt++ {
		m, err := readADBMsg(conn)
		if err != nil {
			return err
		}
		switch m.cmd {
		case adbCmdAuth:
			if m.arg0 != authToken {
				return fmt.Errorf("adb: unexpected AUTH subtype %d", m.arg0)
			}
			sig, err := rsa.SignPKCS1v15(nil, key, crypto.SHA1, m.data)
			if err != nil {
				return fmt.Errorf("adb: signing auth token: %w", err)
			}
			if err := writeADBMsg(conn, adbCmdAuth, authSignature, 0, sig); err != nil {
				return err
			}
		case adbCmdCnxn:
			return nil // authenticated; m.data carries the device identity string, unused.
		default:
			return fmt.Errorf("adb: unexpected message during handshake (cmd=0x%x)", m.cmd)
		}
	}
	return fmt.Errorf("adb: device rejected the authorized key after retries")
}

// nativeADBShell dials target fresh, authenticates and runs one shell
// command, returning whatever stdout the device streamed back. No local adb
// server, no subprocess: ctx's deadline governs the handshake and the whole
// read loop via conn.SetDeadline. The dial itself also gets an explicit,
// short dialer.Timeout independent of ctx cancellation: a silently
// unreachable host (no RST, no SYN-ACK — the common case for a private IP
// that simply has no listener, observed in CI against a test-only address)
// can otherwise leave the OS-level connect() blocked well past what
// cancelling ctx promptly tears down on every platform/kernel.
func nativeADBShell(ctx context.Context, target, shellCmd string) ([]byte, error) {
	dialTimeout := 5 * time.Second
	if dl, ok := ctx.Deadline(); ok {
		if remaining := time.Until(dl); remaining < dialTimeout {
			dialTimeout = remaining
		}
	}
	dialer := net.Dialer{Timeout: dialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", target)
	if err != nil {
		return nil, fmt.Errorf("adb: failed to connect to '%s': %v", target, err)
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}

	key, err := loadADBKey()
	if err != nil {
		return nil, err
	}
	if err := adbHandshake(conn, key); err != nil {
		return nil, fmt.Errorf("adb: device offline (%v)", err)
	}

	const localID = 1
	if err := writeADBMsg(conn, adbCmdOpen, localID, 0, []byte("shell:"+shellCmd+"\x00")); err != nil {
		return nil, fmt.Errorf("adb: device offline (open failed: %v)", err)
	}

	var out bytes.Buffer
	opened := false
	for {
		m, err := readADBMsg(conn)
		if err != nil {
			if opened {
				return out.Bytes(), nil // peer closed the TCP connection instead of sending CLSE
			}
			return nil, fmt.Errorf("adb: device offline (%v)", err)
		}
		switch m.cmd {
		case adbCmdOkay:
			opened = true
		case adbCmdWrte:
			out.Write(m.data)
			if err := writeADBMsg(conn, adbCmdOkay, localID, m.arg0, nil); err != nil {
				return out.Bytes(), nil
			}
		case adbCmdClse:
			return out.Bytes(), nil
		}
	}
}

// runADB replaces the old os/exec("adb", args...) call: no subprocess, no
// local adb server. "connect"/"disconnect" are kept as accepted no-ops so
// adbReconnect's existing disconnect/connect/retry choreography (and its
// HOGPD_ADB_RECONNECT_* logging) still runs unchanged — the native
// transport has no per-target session to reset between calls, since every
// shell invocation dials and authenticates fresh.
func runADB(ctx context.Context, timeout time.Duration, args ...string) ([]byte, error) {
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	switch {
	case len(args) == 2 && (args[0] == "connect" || args[0] == "disconnect"):
		return nil, nil
	case len(args) >= 4 && args[0] == "-s" && args[2] == "shell":
		if haADB.entity != "" {
			return haADBShell(cmdCtx, strings.Join(args[3:], " "))
		}
		return nativeADBShell(cmdCtx, args[1], strings.Join(args[3:], " "))
	default:
		return nil, fmt.Errorf("adb: unsupported invocation %v", args)
	}
}
