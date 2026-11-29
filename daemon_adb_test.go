package main

import (
	"bytes"
	"context"
	"fmt"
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

// Forma real del volcado del MiProjLAS2 (fixture ya usada por
// test_xiaomi_pin.py): cabecera XML, atributos completos y el código con un
// espacio separador. El parser debe aceptarla sin depender de sed.
func TestParseAndroidPasskeyXMLRealDumpShape(t *testing.T) {
	dump := `<?xml version='1.0' encoding='UTF-8' standalone='yes' ?><hierarchy rotation="0">` +
		`<node index="0" text="" resource-id="" class="android.widget.FrameLayout" content-desc="">` +
		`<node index="0" text="Introduce el código" resource-id="x:id/title" class="a" />` +
		`<node index="1" text="482 019" resource-id="x:id/code" class="b" />` +
		`</node></hierarchy>`
	got, err := parseAndroidPasskeyXML([]byte(dump))
	if err != nil || got != 482019 {
		t.Fatalf("passkey=%d err=%v, want 482019 from the real dump shape", got, err)
	}
}

// El diálogo de emparejamiento gana sobre otro texto de seis dígitos en
// pantalla (reloj, fecha, un aviso): el mismo criterio que el arnés probado en
// campo, para no convertir un PIN legible en "ambiguo".
func TestParseAndroidPasskeyXMLPrefersPairingDialogCandidate(t *testing.T) {
	dump := `<hierarchy rotation="0">` +
		`<node text="28/11/2026" resource-id="com.android.systemui:id/date" class="android.widget.TextView" />` +
		`<node text="654321" resource-id="com.android.settings:id/pairing_pin" class="android.widget.TextView" />` +
		`</hierarchy>`
	got, err := parseAndroidPasskeyXML([]byte(dump))
	if err != nil || got != 654321 {
		t.Fatalf("passkey=%d err=%v, want the pairing dialog code 654321", got, err)
	}
	if _, err := parseAndroidPasskeyXML([]byte(`<hierarchy>` +
		`<node text="111111" resource-id="com.android.settings:id/pairing_pin" />` +
		`<node text="222222" resource-id="com.android.settings:id/pairing_pin" />` +
		`</hierarchy>`)); err == nil {
		t.Fatal("two distinct codes inside the dialog must stay ambiguous")
	}
}

func TestADBDumpCommandUsesPrivateTempFileAndCleansUp(t *testing.T) {
	cmd := adbDumpCommand
	for _, want := range []string{
		"umask 077",
		"mktemp /data/local/tmp/hogpd-pin.XXXXXX",
		`trap 'rm -f -- "$d"' EXIT`,
		`trap 'exit 1' HUP INT TERM`,
		`: > "$d" || exit 1`,
		`cat "$d"`,
	} {
		if !strings.Contains(cmd, want) {
			t.Fatalf("dump command is missing %q: %s", want, cmd)
		}
	}
	if strings.Contains(cmd, "/dev/stdout") {
		t.Fatalf("dump must not target /dev/stdout on Android 6: %s", cmd)
	}
	if strings.Contains(cmd, "sed ") || strings.Contains(cmd, "sed\n") {
		t.Fatalf("the projector's toybox sed is broken and must not be used: %s", cmd)
	}
	if !strings.HasSuffix(cmd, "exit 0") {
		t.Fatalf("the dump must force exit 0 after cat: %s", cmd)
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

func TestReadPasskeyADBConnectsAndDumpsThroughDeviceFile(t *testing.T) {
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
	if !strings.Contains(text, "connect 10.23.4.5:5555") {
		t.Fatalf("ADB did not connect to the configured target: %q", text)
	}
	// `uiautomator dump /dev/stdout` does not work on the projector's Android
	// 6.0.1: the dump must go to a device file that is cat'ed and removed.
	if strings.Contains(text, "dump /dev/stdout") {
		t.Fatalf("the Android 6 dump workaround regressed to /dev/stdout: %q", text)
	}
	for _, want := range []string{"uiautomator dump", "cat ", "rm -f "} {
		if !strings.Contains(text, want) {
			t.Fatalf("dump command is missing %q: %q", want, text)
		}
	}
	if strings.Contains(text, "012345") {
		t.Fatal("passkey must never be placed in an ADB command argument")
	}
}

// On the MiProjLAS2, uiautomator writes the XML and is then killed, so adb can
// exit non-zero with a complete hierarchy on stdout. That must be a success,
// not a discarded dump.
func TestReadPasskeyADBAcceptsHierarchyWithNonZeroExit(t *testing.T) {
	logs := captureADBLogs(t)
	stubADB(t,
		adbReply{output: []byte("connected to 10.23.4.5:5555\n")},
		adbReply{output: []byte(`<?xml version="1.0"?><hierarchy><node text="654321"/></hierarchy>`), err: fmt.Errorf("ADB command failed: exit status 137")},
	)

	got, err := readPasskeyADB("10.23.4.5:5555", 2*time.Second, nil)
	if err != nil || got != 654321 {
		t.Fatalf("passkey=%d err=%v, want 654321 despite the killed dump", got, err)
	}
	if !strings.Contains(logs.String(), "HOGPD_ADB_PASSKEY_FOUND") {
		t.Fatalf("a complete hierarchy must count as found:\n%s", logs.String())
	}
	if strings.Contains(logs.String(), "HOGPD_ADB_DUMP_FAILED") {
		t.Fatalf("a non-zero exit with a hierarchy must not be a failed dump:\n%s", logs.String())
	}
}

// The Android 6 dump exits "Killed" (137) after writing the XML. runADB must
// hand that stdout back, otherwise the workaround is dead outside the stub
// runner: the caller is the only place allowed to parse and clear it.
func TestRunADBKeepsStdoutWhenTheCommandExitsNonZero(t *testing.T) {
	dir := t.TempDir()
	adbPath := filepath.Join(dir, "adb")
	script := "#!/bin/sh\nprintf '%s' '<hierarchy><node text=\"012345\"/></hierarchy>'\nexit 137\n"
	if err := os.WriteFile(adbPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)

	output, err := runADB(context.Background(), time.Second, "-s", "10.23.4.5:5555", "shell", adbDumpCommand)
	if err == nil {
		t.Fatal("a non-zero exit must still return an error")
	}
	if !strings.Contains(string(output), "<hierarchy") {
		t.Fatalf("runADB discarded the hierarchy written before the kill: %q", output)
	}
	passkey, err := parseAndroidPasskeyXML(output)
	if err != nil || passkey != 12345 {
		t.Fatalf("passkey=%d err=%v, want 12345 from the partial stdout", passkey, err)
	}
}

// adbReply is one canned answer from the fake ADB runner. A polling loop keeps
// receiving the last reply, so a test can say "connect ok, then empty dumps"
// without enumerating every iteration.
type adbReply struct {
	output []byte
	err    error
}

// captureADBLogs redirects the daemon_adb.go log sink into a buffer so tests
// can assert on HOGPD_ADB_* lines without polluting stdout.
func captureADBLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	prev := adbLogf
	adbLogf = func(format string, args ...any) {
		fmt.Fprintf(buf, format+"\n", args...)
	}
	t.Cleanup(func() { adbLogf = prev })
	return buf
}

// stubADB replaces the ADB runner for the duration of the test and returns a
// pointer to the recorded argv of every call.
func stubADB(t *testing.T, replies ...adbReply) *[][]string {
	t.Helper()
	calls := &[][]string{}
	prev := adbRun
	adbRun = func(_ context.Context, _ time.Duration, args ...string) ([]byte, error) {
		*calls = append(*calls, args)
		reply := replies[min(len(*calls), len(replies))-1]
		return reply.output, reply.err
	}
	t.Cleanup(func() { adbRun = prev })
	return calls
}

func TestReadPasskeyADBLogsConnectFailureWithoutDumping(t *testing.T) {
	logs := captureADBLogs(t)
	calls := stubADB(t, adbReply{err: fmt.Errorf("adb: failed to connect to '10.23.4.5:5555': Connection refused")})

	if _, err := readPasskeyADB("10.23.4.5:5555", time.Second, nil); err == nil {
		t.Fatal("a refused adb connect must fail the passkey read")
	}
	text := logs.String()
	for _, want := range []string{"HOGPD_ADB_CONNECT_START target=10.23.4.5:5555", "HOGPD_ADB_CONNECT_FAILED", "Connection refused"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in logs:\n%s", want, text)
		}
	}
	if strings.Contains(text, "HOGPD_ADB_DUMP_ATTEMPT") {
		t.Fatalf("a failed connect must not attempt a dump:\n%s", text)
	}
	if strings.Contains(text, "HOGPD_ADB_CONNECT_OK") {
		t.Fatalf("a refused connect must not log CONNECT_OK:\n%s", text)
	}
	if len(*calls) != 1 {
		t.Fatalf("adb ran %d times, want only the connect: %v", len(*calls), *calls)
	}
}

// android-tools can answer "failed to connect ..." on stdout with exit status
// zero. That text is the only signal that the transport never came up, so the
// diagnostic must surface it as a connect failure instead of polling forever.
func TestReadPasskeyADBLogsConnectFailureFromStdout(t *testing.T) {
	logs := captureADBLogs(t)
	stubADB(t, adbReply{output: []byte("failed to connect to '10.23.4.5:5555': Connection refused\n")})

	if _, err := readPasskeyADB("10.23.4.5:5555", time.Second, nil); err == nil {
		t.Fatal("adb refused the transport, the read must fail")
	}
	text := logs.String()
	if !strings.Contains(text, "HOGPD_ADB_CONNECT_FAILED") || !strings.Contains(text, "Connection refused") {
		t.Fatalf("stdout refusal must be logged as CONNECT_FAILED:\n%s", text)
	}
	if strings.Contains(text, "HOGPD_ADB_CONNECT_OK") || strings.Contains(text, "HOGPD_ADB_DUMP_ATTEMPT") {
		t.Fatalf("refused transport must not be treated as connected:\n%s", text)
	}
}

func TestReadPasskeyADBLogsEmptyDump(t *testing.T) {
	logs := captureADBLogs(t)
	stubADB(t,
		adbReply{output: []byte("connected to 10.23.4.5:5555\n")},
		adbReply{output: nil},
	)

	if _, err := readPasskeyADB("10.23.4.5:5555", 60*time.Millisecond, nil); err == nil {
		t.Fatal("empty dumps must never yield a passkey")
	}
	text := logs.String()
	for _, want := range []string{"HOGPD_ADB_CONNECT_OK", "HOGPD_ADB_DUMP_ATTEMPT n=1", "HOGPD_ADB_DUMP_EMPTY"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in logs:\n%s", want, text)
		}
	}
}

func TestReadPasskeyADBLogsDumpWithoutValidPasskey(t *testing.T) {
	logs := captureADBLogs(t)
	stubADB(t,
		adbReply{output: []byte("connected to 10.23.4.5:5555\n")},
		adbReply{output: []byte(`<hierarchy><node text="Pairing code"/><node text="123456"/><node text="654321"/></hierarchy>`)},
	)

	if _, err := readPasskeyADB("10.23.4.5:5555", 60*time.Millisecond, nil); err == nil {
		t.Fatal("ambiguous dumps must never yield a passkey")
	}
	text := logs.String()
	if !strings.Contains(text, "HOGPD_ADB_DUMP_NO_PASSKEY candidates=2") {
		t.Fatalf("ambiguous dump must report the candidate count:\n%s", text)
	}
}

func TestReadPasskeyADBLogsDumpFailure(t *testing.T) {
	logs := captureADBLogs(t)
	stubADB(t,
		adbReply{output: []byte("connected to 10.23.4.5:5555\n")},
		adbReply{err: fmt.Errorf("ADB command failed: adb: device offline")},
	)

	if _, err := readPasskeyADB("10.23.4.5:5555", 60*time.Millisecond, nil); err == nil {
		t.Fatal("failed dumps must never yield a passkey")
	}
	text := logs.String()
	if !strings.Contains(text, "HOGPD_ADB_DUMP_FAILED") || !strings.Contains(text, "device offline") {
		t.Fatalf("dump failure must carry the adb diagnostic:\n%s", text)
	}
}

func TestReadPasskeyADBLogsPasskeyFoundWithoutLeakingIt(t *testing.T) {
	logs := captureADBLogs(t)
	stubADB(t,
		adbReply{output: []byte("connected to 10.23.4.5:5555\n")},
		adbReply{output: []byte(`<?xml version="1.0"?><hierarchy><node text="Pairing code"/><node text="123456"/></hierarchy>`)},
	)

	got, err := readPasskeyADB("10.23.4.5:5555", 2*time.Second, nil)
	if err != nil || got != 123456 {
		t.Fatalf("passkey read failed: err=%v", err)
	}
	text := logs.String()
	if !strings.Contains(text, "HOGPD_ADB_PASSKEY_FOUND elapsed_ms=") {
		t.Fatalf("success must log HOGPD_ADB_PASSKEY_FOUND:\n%s", text)
	}
	if strings.Contains(text, "123456") {
		t.Fatalf("the passkey must never appear in logs:\n%s", text)
	}
}

// The announced 60 s budget must be the effective budget: nothing inside the
// poll may cut it short. A mocked adb that never exposes a passkey keeps the
// reader busy until the deadline it was given.
func TestReadPasskeyADBHonoursTheGivenDeadline(t *testing.T) {
	logs := captureADBLogs(t)
	stubADB(t,
		adbReply{output: []byte("connected to 10.23.4.5:5555\n")},
		adbReply{output: []byte(`<hierarchy><node text="Pairing"/></hierarchy>`)},
	)

	timeout := 250 * time.Millisecond
	start := time.Now()
	_, err := readPasskeyADB("10.23.4.5:5555", timeout, nil)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("no passkey was exposed, the read must time out")
	}
	if elapsed < timeout-50*time.Millisecond {
		t.Fatalf("read gave up after %v, before its %v deadline", elapsed, timeout)
	}
	if strings.Contains(logs.String(), "HOGPD_ADB_PASSKEY_FOUND") {
		t.Fatalf("no passkey was present, PASSKEY_FOUND must not be logged:\n%s", logs.String())
	}
}

// In the field the peer drops the link and BlueZ then calls Agent1.Cancel,
// which closes this channel. That is the real reason the poll ends at ~30 s
// instead of at the announced 60 s.
func TestReadPasskeyADBStopsOnCancel(t *testing.T) {
	logs := captureADBLogs(t)
	stubADB(t,
		adbReply{output: []byte("connected to 10.23.4.5:5555\n")},
		adbReply{output: []byte(`<hierarchy><node text="Pairing"/></hierarchy>`)},
	)

	cancel := make(chan struct{})
	time.AfterFunc(20*time.Millisecond, func() { close(cancel) })
	start := time.Now()
	_, err := readPasskeyADB("10.23.4.5:5555", 5*time.Second, cancel)
	elapsed := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("err=%v, want a cancellation", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("cancel took %v, the wait was not interruptible", elapsed)
	}
	if strings.Contains(logs.String(), "HOGPD_ADB_PASSKEY_FOUND") {
		t.Fatalf("a cancelled read must not log PASSKEY_FOUND:\n%s", logs.String())
	}
}

// Un ADB que queda en "device offline" no se recupera repitiendo el mismo
// dump: el remedio probado en campo es disconnect+connect sobre el MISMO target
// antes del siguiente reintento, sin ampliar la ventana.
func TestReadPasskeyADBReconnectsOnDeviceOfflineBeforeRetry(t *testing.T) {
	logs := captureADBLogs(t)
	const target = "10.23.4.5:5555"
	calls := stubADB(t,
		adbReply{output: []byte("connected to " + target + "\n")},
		adbReply{err: fmt.Errorf("ADB command failed: adb: device offline")},
		adbReply{output: []byte("disconnected " + target + "\n")},
		adbReply{output: []byte("connected to " + target + "\n")},
		adbReply{output: []byte(`<?xml version="1.0"?><hierarchy><node text="482 019"/></hierarchy>`)},
	)

	got, err := readPasskeyADB(target, 3*time.Second, nil)
	if err != nil || got != 482019 {
		t.Fatalf("passkey=%d err=%v, want 482019 after reconnecting", got, err)
	}
	want := []string{
		"connect " + target,
		"-s " + target + " shell " + adbDumpCommand,
		"disconnect " + target,
		"connect " + target,
		"-s " + target + " shell " + adbDumpCommand,
	}
	if len(*calls) != len(want) {
		t.Fatalf("adb called %d times, want %d: %q", len(*calls), len(want), *calls)
	}
	for i := range want {
		if strings.Join((*calls)[i], " ") != want[i] {
			t.Errorf("call %d = %q, want %q", i, (*calls)[i], want[i])
		}
	}
	text := logs.String()
	for _, marker := range []string{"HOGPD_ADB_DUMP_FAILED", "HOGPD_ADB_RECONNECT", "HOGPD_ADB_PASSKEY_FOUND"} {
		if !strings.Contains(text, marker) {
			t.Errorf("missing %q in logs:\n%s", marker, text)
		}
	}
	if strings.Contains(text, "482019") || strings.Contains(text, "482 019") {
		t.Fatalf("the passkey leaked into the reconnect logs:\n%s", text)
	}
}

// Solo "device offline" dispara el ciclo disconnect/connect. Otros fallos
// (unauthorized, timeout) conservan el bucle de reintento anterior.
func TestReadPasskeyADBDoesNotReconnectOnOtherDumpErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"unauthorized", fmt.Errorf("ADB command failed: adb: unauthorized")},
		{"timeout", fmt.Errorf("ADB command failed: connection refused (timeout 5s)")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureADBLogs(t)
			const target = "10.23.4.5:5555"
			calls := stubADB(t,
				adbReply{output: []byte("connected to " + target + "\n")},
				adbReply{err: tc.err},
				adbReply{output: []byte(`<?xml version="1.0"?><hierarchy><node text="012345"/></hierarchy>`)},
			)
			got, err := readPasskeyADB(target, 3*time.Second, nil)
			if err != nil || got != 12345 {
				t.Fatalf("passkey=%d err=%v, want 12345 after a plain retry", got, err)
			}
			if len(*calls) != 3 {
				t.Fatalf("adb called %d times, want 3: %q", len(*calls), *calls)
			}
			if strings.Contains(strings.Join(strings.Fields(logs.String()), " "), "HOGPD_ADB_RECONNECT") {
				t.Fatalf("%s must not trigger a reconnect:\n%s", tc.name, logs.String())
			}
			if strings.Contains(logs.String(), "012345") {
				t.Fatalf("the passkey leaked into logs:\n%s", logs.String())
			}
		})
	}
}

func TestADBDeviceOfflineDetectionIsSpecific(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"ADB command failed: adb: device offline", true},
		{"ADB command failed: error: device offline", true},
		{"adb: device not found", true},
		{"adb: device '192.0.2.99:5555' not found", true},
		{`adb: device "192.0.2.99:5555" not found`, true},
		{"adb: no devices/emulators found", true},
		{"adb: no device/emulator found", true},
		{"adb: device unauthorized: pin file not found", false},
		{"ADB command failed: adb: unauthorized", false},
		{"ADB command failed: connection refused (timeout 5s)", false},
	} {
		got := adbDeviceOffline(fmt.Errorf("%s", tc.text))
		if got != tc.want {
			t.Errorf("adbDeviceOffline(%q)=%v, want %v", tc.text, got, tc.want)
		}
	}
}

// Un daemon ADB recien arrancado no tiene transporte: el primer "am start"
// con -s responde "device '<target>' not found" (no "device offline"). El
// auto-AddRemote debe reconectar igual y reintentar, no esperar 20 s.
func TestAddRemoteReconnectsWhenADBTargetNotYetKnown(t *testing.T) {
	logs := captureADBLogs(t)
	const target = "192.0.2.99:5555"
	calls := stubADB(t,
		adbReply{err: fmt.Errorf("adb: device '%s' not found", target)},
		adbReply{output: []byte("disconnected " + target)},
		adbReply{output: []byte("connected to " + target)},
		adbReply{output: []byte("Starting: Intent { act=com.xiaomi.mitv.settings.ADD_REMOTE }")},
	)
	if err := adbStartAddRemote(context.Background(), target, time.Now().Add(10*time.Second)); err != nil {
		t.Fatalf("addremote must succeed after reconnect: %v", err)
	}
	if len(*calls) != 4 {
		t.Fatalf("adb calls=%d, want 4: %q", len(*calls), *calls)
	}
	first := strings.Join((*calls)[0], " ")
	if !strings.Contains(first, " am start ") || !strings.Contains(first, addRemoteAction) {
		t.Fatalf("first call must be am start: %q", (*calls)[0])
	}
	if !strings.Contains(strings.Join((*calls)[1], " "), "disconnect") ||
		!strings.Contains(strings.Join((*calls)[2], " "), "connect") {
		t.Fatalf("expected disconnect/connect retry: %q", *calls)
	}
	if !strings.Contains(strings.Join((*calls)[3], " "), " am start ") {
		t.Fatalf("last call must retry am start: %q", (*calls)[3])
	}
	text := logs.String()
	for _, want := range []string{"HOGPD_ADB_ADDREMOTE_START", "HOGPD_ADB_RECONNECT_OK", "HOGPD_ADB_ADDREMOTE_OK"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in logs:\n%s", want, text)
		}
	}
}

func TestADBReconnectDoesNotClaimSuccessWhenDisconnectFails(t *testing.T) {
	logs := captureADBLogs(t)
	const target = "10.23.4.5:5555"
	stubADB(t,
		adbReply{output: []byte("connected to " + target + "\n")},
		adbReply{err: fmt.Errorf("ADB command failed: adb: device offline")},
		adbReply{err: fmt.Errorf("ADB command failed: device not found")},
		adbReply{output: []byte("connected to " + target + "\n")},
		adbReply{output: []byte(`<hierarchy><node text="012345"/></hierarchy>`)},
	)
	if got, err := readPasskeyADB(target, 3*time.Second, nil); err != nil || got != 12345 {
		t.Fatalf("passkey=%d err=%v, want the retry to continue", got, err)
	}
	text := logs.String()
	if !strings.Contains(text, "HOGPD_ADB_RECONNECT_FAILED stage=disconnect") {
		t.Fatalf("disconnect failure must be logged:\n%s", text)
	}
	if strings.Contains(text, "HOGPD_ADB_RECONNECT_OK") {
		t.Fatalf("a partial reconnect must not be reported as OK:\n%s", text)
	}
}

func TestRunADBReportsStderrDiagnostic(t *testing.T) {
	dir := t.TempDir()
	adbPath := filepath.Join(dir, "adb")
	script := "#!/bin/sh\necho 'adb: device offline' >&2\nexit 1\n"
	if err := os.WriteFile(adbPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)

	_, err := runADB(context.Background(), time.Second, "-s", "10.23.4.5:5555", "shell", "true")
	if err == nil || !strings.Contains(err.Error(), "device offline") {
		t.Fatalf("err=%v, stderr diagnostic was discarded", err)
	}
}

func TestADBSanitizeRedactsSixDigitValues(t *testing.T) {
	got := adbSanitize("pin 123456 for 10.23.4.5:5555")
	if strings.Contains(got, "123456") {
		t.Fatalf("six-digit value survived sanitising: %q", got)
	}
	if !strings.Contains(got, "10.23.4.5:5555") {
		t.Fatalf("the diagnostic was over-redacted: %q", got)
	}
}
