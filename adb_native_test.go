package main

// Tests for the native Go ADB transport (adb_native.go). These replace the
// old PATH-injected fake `adb` binary tests that exercised os/exec, which no
// longer applies: runADB now dials the wire protocol directly, so the test
// double here is a minimal fake adbd TCP server instead of a fake binary.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeTestADBKey generates a throwaway RSA key and places it where
// loadADBKey expects it (HOME/.android/adbkey), mirroring what run.sh does
// in production with the add-on's real, already-authorized key.
func writeTestADBKey(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".android")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der := x509.MarshalPKCS1PrivateKey(key)
	block := &pem.Block{Type: "RSA PRIVATE KEY", Bytes: der}
	if err := os.WriteFile(filepath.Join(dir, "adbkey"), pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
}

// fakeADBD is a minimal adbd stand-in: enough of the wire protocol to drive
// nativeADBShell through CNXN+AUTH+OPEN+WRTE+CLSE. It does not verify the
// RSA signature (that is Go's crypto/rsa, already covered by the stdlib's
// own tests) — it only exercises this package's framing and stream handling.
type fakeADBD struct {
	ln       net.Listener
	shellOut []byte // bytes streamed back for any "shell:" OPEN
	wroteCmd chan string
}

func startFakeADBD(t *testing.T, shellOut []byte) *fakeADBD {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeADBD{ln: ln, shellOut: shellOut, wroteCmd: make(chan string, 1)}
	t.Cleanup(func() { _ = ln.Close() })
	go f.serveOne(t)
	return f
}

func (f *fakeADBD) serveOne(t *testing.T) {
	conn, err := f.ln.Accept()
	if err != nil {
		return
	}
	defer conn.Close()

	// CNXN from client.
	if _, err := readADBMsg(conn); err != nil {
		return
	}
	// Challenge with AUTH TOKEN (20 bytes, content irrelevant to this fake).
	token := make([]byte, 20)
	if err := writeADBMsg(conn, adbCmdAuth, authToken, 0, token); err != nil {
		return
	}
	// Client answers with AUTH SIGNATURE; accept unconditionally and move on.
	if _, err := readADBMsg(conn); err != nil {
		return
	}
	if err := writeADBMsg(conn, adbCmdCnxn, 0x01000000, adbMaxData, []byte("device::\x00")); err != nil {
		return
	}

	// OPEN "shell:<cmd>".
	m, err := readADBMsg(conn)
	if err != nil || m.cmd != adbCmdOpen {
		return
	}
	cmd := strings.TrimSuffix(strings.TrimPrefix(string(m.data), "shell:"), "\x00")
	select {
	case f.wroteCmd <- cmd:
	default:
	}
	remoteLocalID := m.arg0
	const serverStreamID = 7
	if err := writeADBMsg(conn, adbCmdOkay, serverStreamID, remoteLocalID, nil); err != nil {
		return
	}
	if len(f.shellOut) > 0 {
		if err := writeADBMsg(conn, adbCmdWrte, serverStreamID, remoteLocalID, f.shellOut); err != nil {
			return
		}
		if _, err := readADBMsg(conn); err != nil { // client's OKAY ack
			return
		}
	}
	_ = writeADBMsg(conn, adbCmdClse, serverStreamID, remoteLocalID, nil)
}

func TestNativeADBShellRunsCommandAndReturnsOutput(t *testing.T) {
	writeTestADBKey(t)
	xml := []byte(`<?xml version="1.0"?><hierarchy><node text="012345"/></hierarchy>`)
	fake := startFakeADBD(t, xml)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := nativeADBShell(ctx, fake.ln.Addr().String(), "uiautomator dump /tmp/x; cat /tmp/x")
	if err != nil {
		t.Fatalf("nativeADBShell returned error: %v", err)
	}
	if !bytes.Equal(out, xml) {
		t.Fatalf("output = %q, want %q", out, xml)
	}
	select {
	case got := <-fake.wroteCmd:
		if got != "uiautomator dump /tmp/x; cat /tmp/x" {
			t.Fatalf("server received shell command %q, want the exact dump command", got)
		}
	case <-time.After(time.Second):
		t.Fatal("server never received the shell command")
	}
}

// Mirrors the Android 6 "uiautomator dumps then gets killed" behaviour: the
// fake server here only ever sends WRTE+CLSE (no separate "exit status"
// concept exists in the ADB wire protocol itself — a non-zero shell exit is
// just more bytes followed by CLSE), so this is really testing that partial
// output surviving to CLSE is returned intact rather than dropped.
func TestNativeADBShellReturnsPartialOutputBeforeClose(t *testing.T) {
	writeTestADBKey(t)
	partial := []byte(`<hierarchy><node text="654321"/></hierarchy>`)
	fake := startFakeADBD(t, partial)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := nativeADBShell(ctx, fake.ln.Addr().String(), adbDumpCommand)
	if err != nil {
		t.Fatalf("nativeADBShell returned error: %v", err)
	}
	passkey, perr := parseAndroidPasskeyXML(out)
	if perr != nil || passkey != 654321 {
		t.Fatalf("passkey=%d err=%v, want 654321 from the partial stdout: %q", passkey, perr, out)
	}
}

func TestRunADBDispatchesConnectDisconnectAsNoOpsAndShellNatively(t *testing.T) {
	writeTestADBKey(t)
	xml := []byte(`<hierarchy><node text="999999"/></hierarchy>`)
	fake := startFakeADBD(t, xml)

	if out, err := runADB(context.Background(), time.Second, "connect", "irrelevant:5555"); err != nil || out != nil {
		t.Fatalf("connect no-op = (%q, %v), want (nil, nil)", out, err)
	}

	out, err := runADB(context.Background(), 3*time.Second, "-s", fake.ln.Addr().String(), "shell", adbDumpCommand)
	if err != nil {
		t.Fatalf("runADB shell dispatch failed: %v", err)
	}
	if !bytes.Equal(out, xml) {
		t.Fatalf("runADB shell output = %q, want %q", out, xml)
	}
}

func TestRunADBRejectsUnsupportedInvocation(t *testing.T) {
	if _, err := runADB(context.Background(), time.Second, "pair", "something"); err == nil {
		t.Fatal("an unrecognized verb must fail closed, not silently no-op")
	}
}
