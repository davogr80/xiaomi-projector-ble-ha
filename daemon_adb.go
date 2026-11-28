package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	adbCommandLimit = 5 * time.Second
	adbPollInterval = 700 * time.Millisecond
)

// adbLogf is the only log sink of the ADB reader. It is a variable so tests
// can capture the HOGPD_ADB_* diagnostics without touching stdout. Only
// non-secret facts go through it: the target endpoint, adb's own transport
// diagnostics, attempt counters and timings. The passkey never does.
var adbLogf = func(format string, args ...any) {
	fmt.Printf(format+"\n", args...)
}

// adbRun executes one adb invocation. It is a variable so the passkey reader
// can be exercised without an adb binary or a device (there is none in CI and
// none in the field, which is exactly what this instrumentation is for).
var adbRun = runADB

// validateADBTarget restricts the ADB transport to an explicit local IPv4
// endpoint. The peer MAC remains the independent BlueZ authorization boundary.
func validateADBTarget(target string) error {
	host, portText, err := net.SplitHostPort(target)
	if err != nil || host == "" {
		return fmt.Errorf("adb-target debe ser una IPv4 privada y un puerto")
	}
	ip := net.ParseIP(host)
	port, portErr := strconv.Atoi(portText)
	if ip == nil || ip.To4() == nil || (!ip.IsPrivate() && !ip.IsLoopback()) || portErr != nil || port < 1 || port > 65535 {
		return fmt.Errorf("adb-target debe ser una IPv4 privada y un puerto válido")
	}
	return nil
}

// parseAndroidPasskeyXML extracts a single unambiguous six-digit text value
// from UIAutomator's streamed hierarchy. It never logs or persists the XML.
func parseAndroidPasskeyXML(output []byte) (uint32, error) {
	passkey, _, err := parseAndroidPasskeyXMLCount(output)
	return passkey, err
}

// parseAndroidPasskeyXMLCount is parseAndroidPasskeyXML plus the number of
// distinct six-digit candidates it saw. The count is a safe diagnostic (it
// tells "wrong screen" apart from "two codes on screen"); the values are not.
func parseAndroidPasskeyXMLCount(output []byte) (uint32, int, error) {
	start := bytes.Index(output, []byte("<hierarchy"))
	if start < 0 {
		return 0, 0, fmt.Errorf("UIAutomator hierarchy missing")
	}
	const rootEnd = "</hierarchy>"
	relEnd := bytes.Index(output[start:], []byte(rootEnd))
	if relEnd < 0 {
		return 0, 0, fmt.Errorf("UIAutomator hierarchy incomplete")
	}
	hierarchy := output[start : start+relEnd+len(rootEnd)]
	decoder := xml.NewDecoder(bytes.NewReader(hierarchy))
	candidates := make(map[uint32]struct{})
	for {
		tok, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, 0, fmt.Errorf("UIAutomator hierarchy invalid")
		}
		el, ok := tok.(xml.StartElement)
		if !ok || el.Name.Local != "node" {
			continue
		}
		for _, attr := range el.Attr {
			if attr.Name.Local != "text" {
				continue
			}
			text := strings.Map(func(r rune) rune {
				if unicode.IsSpace(r) {
					return -1
				}
				return r
			}, attr.Value)
			n, err := parsePasskeyDigits(text)
			if err == nil {
				candidates[uint32(n)] = struct{}{}
			}
		}
	}
	if len(candidates) != 1 {
		return 0, len(candidates), fmt.Errorf("UIAutomator did not expose one unambiguous passkey")
	}
	for n := range candidates {
		return n, len(candidates), nil
	}
	return 0, 0, fmt.Errorf("UIAutomator passkey missing")
}

// sixDigits matches any run of six decimal digits so it can be redacted before
// adb's own output reaches the log. No passkey is ever formatted into a
// message here, but adb is not a trusted formatter: a transport error that
// echoed the code must not be the one place it leaks.
var sixDigits = regexp.MustCompile(`[0-9]{6}`)

// adbSanitize turns raw adb output into one bounded, single-line diagnostic.
func adbSanitize(text string) string {
	line := strings.TrimSpace(strings.Join(strings.Fields(text), " "))
	line = sixDigits.ReplaceAllString(line, "[redacted]")
	const maxLen = 300
	if len(line) > maxLen {
		line = line[:maxLen] + "…"
	}
	return line
}

// adbDetail renders an error for a HOGPD_ADB_* line without ever exposing a
// passkey.
func adbDetail(err error) string {
	if err == nil {
		return ""
	}
	return adbSanitize(err.Error())
}

// adbConnectRefusal reports adb's own refusal text. `adb connect` answers
// "failed to connect ..." on stdout, sometimes with exit status zero, so the
// output text — not the exit code — is the authoritative "no transport" signal.
func adbConnectRefusal(output []byte) string {
	text := adbSanitize(string(output))
	lower := strings.ToLower(text)
	for _, marker := range []string{"failed to connect", "cannot connect", "unable to connect"} {
		if strings.Contains(lower, marker) {
			return text
		}
	}
	return ""
}

func runADB(ctx context.Context, timeout time.Duration, args ...string) ([]byte, error) {
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, "adb", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		clear(output)
		// adb's stderr is the only place that says *why* it failed
		// ("unauthorized", "device offline", "connection refused"...). It is
		// not secret, and dropping it left every field attempt blind.
		detail := adbSanitize(stderr.String())
		if detail == "" {
			detail = adbSanitize(err.Error())
		}
		if cmdCtx.Err() != nil {
			detail = strings.TrimSpace(detail + " (timeout " + timeout.String() + ")")
		}
		return nil, fmt.Errorf("ADB command failed: %s", detail)
	}
	return output, nil
}

// readPasskeyADB connects only to the configured target and polls UIAutomator
// until the pairing deadline. The hierarchy is streamed through stdout (not a
// device file), parsed in memory, and its byte buffer is cleared immediately.
//
// Every stage logs a HOGPD_ADB_* line: connect, each dump attempt, and whether
// the dump was empty, unparseable or carried the passkey. The passkey value
// itself is never logged — only that it was found and after how long.
//
// The timeout passed in is honoured in full: the local context derives from
// context.Background() (no inherited deadline) and the only early exit is the
// cancel channel, which Agent1.Cancel closes *after* BlueZ sees the peer drop
// the link. Nothing here shortens a 60 s budget to ~30 s; that 30 s is the
// peer disconnecting (reason 0x13) while this reader is still polling.
func readPasskeyADB(target string, timeout time.Duration, cancel <-chan struct{}) (uint32, error) {
	started := time.Now()
	if err := validateADBTarget(target); err != nil {
		adbLogf("HOGPD_ADB_CONNECT_FAILED target=%q detail=%q", target, adbDetail(err))
		return 0, err
	}
	if timeout <= 0 {
		adbLogf("HOGPD_ADB_CONNECT_FAILED target=%q detail=%q", target, "passkey timeout")
		return 0, fmt.Errorf("passkey timeout")
	}

	ctx, stop := context.WithCancel(context.Background())
	finished := make(chan struct{})
	go func() {
		select {
		case <-cancel:
			stop()
		case <-finished:
		}
	}()
	defer func() {
		close(finished)
		stop()
	}()

	deadline := time.Now().Add(timeout)
	adbLogf("HOGPD_ADB_CONNECT_START target=%s", target)
	connectTimeout := min(adbCommandLimit, time.Until(deadline))
	connected, err := adbRun(ctx, connectTimeout, "connect", target)
	if err != nil {
		detail := adbDetail(err)
		clear(connected)
		adbLogf("HOGPD_ADB_CONNECT_FAILED target=%s detail=%q", target, detail)
		return 0, fmt.Errorf("ADB connection failed")
	}
	if refusal := adbConnectRefusal(connected); refusal != "" {
		clear(connected)
		adbLogf("HOGPD_ADB_CONNECT_FAILED target=%s detail=%q", target, refusal)
		return 0, fmt.Errorf("ADB connection failed")
	}
	clear(connected)
	adbLogf("HOGPD_ADB_CONNECT_OK target=%s", target)

	attempt := 0
	for {
		if ctx.Err() != nil {
			return 0, fmt.Errorf("ADB passkey read cancelled")
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return 0, fmt.Errorf("passkey timeout")
		}
		attempt++
		adbLogf("HOGPD_ADB_DUMP_ATTEMPT n=%d", attempt)
		output, readErr := adbRun(ctx, min(adbCommandLimit, remaining), "-s", target, "shell", "uiautomator", "dump", "/dev/stdout")
		switch {
		case readErr != nil:
			clear(output)
			adbLogf("HOGPD_ADB_DUMP_FAILED n=%d detail=%q", attempt, adbDetail(readErr))
		case len(bytes.TrimSpace(output)) == 0:
			clear(output)
			adbLogf("HOGPD_ADB_DUMP_EMPTY n=%d", attempt)
		default:
			passkey, candidates, parseErr := parseAndroidPasskeyXMLCount(output)
			clear(output)
			if parseErr == nil {
				adbLogf("HOGPD_ADB_PASSKEY_FOUND elapsed_ms=%d", time.Since(started).Milliseconds())
				return passkey, nil
			}
			adbLogf("HOGPD_ADB_DUMP_NO_PASSKEY candidates=%d n=%d detail=%q", candidates, attempt, adbDetail(parseErr))
		}

		pause := min(adbPollInterval, time.Until(deadline))
		if pause <= 0 {
			return 0, fmt.Errorf("passkey timeout")
		}
		timer := time.NewTimer(pause)
		select {
		case <-ctx.Done():
			timer.Stop()
			return 0, fmt.Errorf("ADB passkey read cancelled")
		case <-timer.C:
		}
	}
}
