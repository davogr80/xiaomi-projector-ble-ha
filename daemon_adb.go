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
	// addRemoteSequenceLimit is the total budget for one maybeStartAddRemote
	// call: up to 4 adb invocations (am start, disconnect, connect, retried am
	// start), each capped at adbCommandLimit by the min() at every call site.
	// A single adbCommandLimit here starved the retry after a slow `adb
	// connect` (~4s observed in the field): the deadline expired mid-sequence
	// and adbStartAddRemote returned "context deadline exceeded" without ever
	// reaching the retried am start (verified in production 2026-11-29).
	addRemoteSequenceLimit = 4 * adbCommandLimit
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

// passkeyDialogResourceIDs are the resource ids the projector's pairing dialog
// uses for the code. They are the same set the ADB harness in xiaomi_pin.py
// matches, so a code inside the dialog wins over unrelated six-digit text on
// screen; without them a background value would turn a readable PIN into
// "ambiguous" and burn the window.
var passkeyDialogResourceIDs = regexp.MustCompile(
	`^(com\.android\.(tv\.)?settings|com\.xiaomi\.mitv\.settings):id/(pairing_key|pairing_code|pairing_pin|passkey|pin_code)$`)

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
	anyCandidate := make(map[uint32]struct{})
	dialogCandidate := make(map[uint32]struct{})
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
		var text, resourceID string
		for _, attr := range el.Attr {
			switch attr.Name.Local {
			case "text":
				text = attr.Value
			case "resource-id":
				resourceID = attr.Value
			}
		}
		// The real dump carries the code with a separating space ("482 019").
		text = strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) {
				return -1
			}
			return r
		}, text)
		n, err := parsePasskeyDigits(text)
		if err != nil {
			continue
		}
		anyCandidate[uint32(n)] = struct{}{}
		if passkeyDialogResourceIDs.MatchString(resourceID) {
			dialogCandidate[uint32(n)] = struct{}{}
		}
	}
	if len(dialogCandidate) == 1 {
		for n := range dialogCandidate {
			return n, len(anyCandidate), nil
		}
	}
	if len(dialogCandidate) == 0 && len(anyCandidate) == 1 {
		for n := range anyCandidate {
			return n, len(anyCandidate), nil
		}
	}
	return 0, len(anyCandidate), fmt.Errorf("UIAutomator did not expose one unambiguous passkey")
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

// A stale "device offline" transport and a freshly started daemon ADB with no
// transport at all ("device '<target>' not found", or adb's plural
// "no devices/emulators found") are repaired by the same disconnect/connect
// sequence. Patterns are deliberately narrow: "device unauthorized: pin file
// not found" is not a missing transport and must keep its original behaviour.
var (
	adbDeviceNotFound = regexp.MustCompile(`(?i)\bdevice\s+(?:'[^']*'|"[^"]*")?\s*not found\b`)
	adbNoDevicesFound = regexp.MustCompile(`(?i)\bno devices?\s*/\s*emulators? found\b`)
)

func adbDeviceOffline(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(adbDetail(err))
	return strings.Contains(text, "device offline") ||
		adbDeviceNotFound.MatchString(text) ||
		adbNoDevicesFound.MatchString(text)
}

// adbReconnect performs the manual recovery sequence that worked on the
// projector: disconnect and connect the configured target before the next dump.
// It runs inside the existing passkey window and never logs the dump contents.
func adbReconnect(ctx context.Context, target string, deadline time.Time) {
	adbLogf("HOGPD_ADB_RECONNECT_START target=%s", target)
	failed := false
	for _, stage := range []string{"disconnect", "connect"} {
		remaining := time.Until(deadline)
		if ctx.Err() != nil || remaining <= 0 {
			return
		}
		out, err := adbRun(ctx, min(adbCommandLimit, remaining), stage, target)
		refusal := adbConnectRefusal(out)
		clear(out)
		if err != nil || refusal != "" {
			detail := adbDetail(err)
			if refusal != "" {
				detail = refusal
			}
			if detail == "" {
				detail = "no response"
			}
			adbLogf("HOGPD_ADB_RECONNECT_FAILED stage=%s target=%s detail=%q", stage, target, detail)
			failed = true
		}
	}
	if !failed {
		adbLogf("HOGPD_ADB_RECONNECT_OK target=%s", target)
	}
}

// addRemoteAction is Xiaomi's own pairing screen. A passive BLE advertisement
// is not enough to make the projector reconnect after a Pi reboot; this
// activity starts the BleRemoteControllerService scan that does connect.
const addRemoteAction = "com.xiaomi.mitv.settings.ADD_REMOTE"

const (
	addRemoteDelay   = 5 * time.Second
	addRemoteBackoff = 20 * time.Second
)

// adbStartAddRemote launches the pairing screen through the already configured
// ADB target. The device-offline recovery reuses the field-proven helper and
// never changes the retry policy of the passkey reader.
func adbStartAddRemote(ctx context.Context, target string, deadline time.Time) error {
	args := []string{"-s", target, "shell", "am", "start", "-W", "-a", addRemoteAction}
	adbLogf("HOGPD_ADB_ADDREMOTE_START target=%s", target)
	out, err := adbRun(ctx, min(adbCommandLimit, time.Until(deadline)), args...)
	refusal := adbConnectRefusal(out)
	clear(out)
	if adbDeviceOffline(err) {
		adbReconnect(ctx, target, deadline)
		out, err = adbRun(ctx, min(adbCommandLimit, time.Until(deadline)), args...)
		refusal = adbConnectRefusal(out)
		clear(out)
	}
	if err != nil || refusal != "" {
		detail := adbDetail(err)
		if refusal != "" {
			detail = refusal
		}
		if detail == "" {
			detail = "no response"
		}
		adbLogf("HOGPD_ADB_ADDREMOTE_FAILED target=%s detail=%q", target, detail)
		return fmt.Errorf("am start: %s", detail)
	}
	adbLogf("HOGPD_ADB_ADDREMOTE_OK target=%s", target)
	return nil
}

// maybeStartAddRemote runs from the 1 s supervisor. It only acts while the
// daemon is really advertising without a link in ADB mode; a connected peer,
// a quiet window, a stale BlueZ or no configured target all leave the
// projector screen untouched. The backoff is pushed before the launch so a
// slow ADB call cannot overlap a second one.
func (d *daemon) maybeStartAddRemote(now time.Time) {
	d.mu.Lock()
	if d.adbTarget == "" || !d.commissioning || !d.advertising || d.connected || d.bluezStale ||
		d.quietActive(now) || now.Before(d.addRemoteNextAt) {
		d.mu.Unlock()
		return
	}
	target := d.adbTarget
	deadline := addRemoteDeadline(now)
	d.addRemoteNextAt = now.Add(addRemoteBackoff)
	d.mu.Unlock()

	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	_ = adbStartAddRemote(ctx, target, deadline)
}

// addRemoteDeadline is the pure budget calculation maybeStartAddRemote uses,
// isolated so a test can assert the fix without sleeping real wall-clock
// seconds: the full sequence (am start, disconnect, connect, retried am
// start) must get addRemoteSequenceLimit, not a single adbCommandLimit.
func addRemoteDeadline(now time.Time) time.Time {
	return now.Add(addRemoteSequenceLimit)
}

// adbDumpCommand reads the UI hierarchy through a device-side temp file.
// `uiautomator dump /dev/stdout` does not work on the MiProjLAS2 (Android
// 6.0.1): that build only writes the XML to a real path and is then killed, so
// a non-zero exit status does not mean the dump failed (verified on the
// projector on 2026-11-28; the toybox `sed` of the same build is also broken,
// which is why the extraction stays in Go and never uses sed). The command is
// the same mktemp/0600/trap sequence the field-proven xiaomi_pin.py harness
// uses: the file is created empty, so only this dump can fill it, and it is
// removed on normal exit and on HUP/INT/TERM (adb timing out closes the device
// shell with SIGHUP). The exit status is forced to zero so adb does not throw
// away what cat already wrote.
const adbDumpCommand = `umask 077; d=$(mktemp /data/local/tmp/hogpd-pin.XXXXXX 2>/dev/null) || d=/data/local/tmp/hogpd-pin.$$; ` +
	`trap 'rm -f -- "$d"' EXIT; trap 'exit 1' HUP INT TERM; : > "$d" || exit 1; ` +
	`uiautomator dump "$d" >/dev/null 2>&1; cat "$d" 2>/dev/null; exit 0`

func runADB(ctx context.Context, timeout time.Duration, args ...string) ([]byte, error) {
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, "adb", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		// stdout is returned alongside the error on purpose: on Android 6 the
		// dump command can exit non-zero after cat already printed a complete
		// hierarchy (the system kills uiautomator after writing the file). The
		// caller parses what arrived and clears the buffer afterwards.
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
		return output, fmt.Errorf("ADB command failed: %s", detail)
	}
	return output, nil
}

// readPasskeyADB connects only to the configured target and polls UIAutomator
// until the pairing deadline. On the MiProjLAS2 the hierarchy has to go through
// a 0600 device-side temp file (see adbDumpCommand) because /dev/stdout is
// broken on that firmware; the file is cat'ed back, parsed in memory, and the
// byte buffer is cleared immediately.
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
		output, readErr := adbRun(ctx, min(adbCommandLimit, remaining), "-s", target, "shell", adbDumpCommand)
		switch {
		case len(bytes.TrimSpace(output)) > 0:
			// stdout wins over the exit status: on this firmware uiautomator
			// writes the XML and is killed afterwards, so a non-zero status
			// with a complete hierarchy is a success, not a failure.
			passkey, candidates, parseErr := parseAndroidPasskeyXMLCount(output)
			clear(output)
			if parseErr == nil {
				adbLogf("HOGPD_ADB_PASSKEY_FOUND elapsed_ms=%d", time.Since(started).Milliseconds())
				return passkey, nil
			}
			detail := adbDetail(parseErr)
			if readErr != nil {
				detail = strings.TrimSpace(detail + " " + adbDetail(readErr))
			}
			adbLogf("HOGPD_ADB_DUMP_NO_PASSKEY candidates=%d n=%d detail=%q", candidates, attempt, detail)
		case readErr != nil:
			clear(output)
			adbLogf("HOGPD_ADB_DUMP_FAILED n=%d detail=%q", attempt, adbDetail(readErr))
			if adbDeviceOffline(readErr) {
				adbReconnect(ctx, target, deadline)
			}
		default:
			clear(output)
			adbLogf("HOGPD_ADB_DUMP_EMPTY n=%d", attempt)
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
