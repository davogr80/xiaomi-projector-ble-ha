package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseAndroidPasskeyXML(t *testing.T) {
	xml := []byte(`<?xml version="1.0"?><hierarchy><node text="Pairing code"/><node text="012345"/></hierarchy>\nUI hierarchy dumped to: /dev/stdout\n`)
	got, err := parseAndroidPasskeyXML(xml)
	if err != nil || got != 12345 {
		t.Fatalf("passkey=%d err=%v, want 12345", got, err)
	}
}

func TestParseAndroidPasskeyXMLRejectsMissingOrAmbiguousCode(t *testing.T) {
	for _, tc := range []struct {
		name string
		xml  string
	}{
		{"missing", `<hierarchy><node text="Pairing"/></hierarchy>`},
		{"ambiguous", `<hierarchy><node text="123456"/><node text="654321"/></hierarchy>`},
		{"not six digits", `<hierarchy><node text="12345x"/></hierarchy>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseAndroidPasskeyXML([]byte(tc.xml)); err == nil {
				t.Fatal("invalid UI hierarchy must not yield a passkey")
			}
		})
	}
}

func TestValidateADBTargetRequiresPrivateIPv4AndValidPort(t *testing.T) {
	for _, target := range []string{"10.23.4.5:5555", "127.0.0.1:5555"} {
		if err := validateADBTarget(target); err != nil {
			t.Errorf("target %q rejected: %v", target, err)
		}
	}
	for _, target := range []string{"", "example.com:5555", "203.0.113.8:5555", "10.0.0.1:0", "10.0.0.1:65536", "10.0.0.1", "10.0.0.1:5555;id"} {
		if err := validateADBTarget(target); err == nil {
			t.Errorf("target %q should be rejected", target)
		}
	}
}

func TestReadPasskeyADBConnectsAndReadsStdoutWithoutDeviceFile(t *testing.T) {
	dir := t.TempDir()
	callsPath := filepath.Join(dir, "calls")
	adbPath := filepath.Join(dir, "adb")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$ADB_TEST_CALLS"
if [ "$1" = "connect" ]; then exit 0; fi
printf '%s' '<?xml version="1.0"?><hierarchy><node text="012345"/></hierarchy>\nUI hierarchy dumped to: /dev/stdout\n'
`
	if err := os.WriteFile(adbPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("ADB_TEST_CALLS", callsPath)

	got, err := readPasskeyADB("10.23.4.5:5555", 2*time.Second, nil)
	if err != nil || got != 12345 {
		t.Fatalf("passkey=%d err=%v, want 12345", got, err)
	}
	calls, err := os.ReadFile(callsPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(calls)
	if !strings.Contains(text, "connect 10.23.4.5:5555") || !strings.Contains(text, "-s 10.23.4.5:5555 shell uiautomator dump /dev/stdout") {
		t.Fatalf("ADB did not connect to the configured target and stream the UI hierarchy: %q", text)
	}
	if strings.Contains(text, "012345") {
		t.Fatal("passkey must never be placed in an ADB command argument")
	}
}
