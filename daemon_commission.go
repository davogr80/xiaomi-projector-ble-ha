package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

// Commissioning is an explicit, time-bounded exception to the daemon's
// "bond required" rule. It never removes bonds. Passkey Entry is the default.
// Opt-in JustWorks allows an unauthenticated bond, limited by the configured
// peer MAC and the duration of the window. The GATT application registered by
// runDaemon stays alive across the window and after the bond is confirmed.
const commissionAgentPath = dbus.ObjectPath("/hogpd/agent")

type commissionAgent struct {
	d          *daemon
	peer       dbus.ObjectPath
	justWorks  bool
	adbPasskey bool
}

func rejected() *dbus.Error { return dbus.NewError("org.bluez.Error.Rejected", nil) }

func (a *commissionAgent) Release() *dbus.Error { return nil }

func (a *commissionAgent) Cancel() *dbus.Error {
	fmt.Println("HOGPD_COMMISSION_CANCELLED")
	a.d.cancelPendingPasskey()
	return nil
}

func (a *commissionAgent) onlyPeer(kind string, p dbus.ObjectPath) *dbus.Error {
	if p == a.peer {
		fmt.Printf("HOGPD_AGENT_REJECTED method=%s\n", kind)
	}
	return rejected()
}

func (a *commissionAgent) RequestPinCode(p dbus.ObjectPath) (string, *dbus.Error) {
	return "", a.onlyPeer("RequestPinCode", p)
}

func (a *commissionAgent) DisplayPinCode(p dbus.ObjectPath, _ string) *dbus.Error {
	return a.onlyPeer("DisplayPinCode", p)
}

// allowJustWorks accepts the selected peer only while commissioning is active.
// BlueZ may use RequestAuthorization for an SSP JustWorks exchange that does
// not require numeric confirmation, so both Agent1 callbacks share this gate.
func (a *commissionAgent) allowJustWorks(p dbus.ObjectPath, method, event string) *dbus.Error {
	if !a.justWorks || p != a.peer {
		return a.onlyPeer(method, p)
	}
	a.d.mu.Lock()
	if !a.d.commissioning || !time.Now().Before(a.d.commissionUntil) {
		a.d.mu.Unlock()
		return a.onlyPeer(method, p)
	}
	a.d.pairSeen = true
	a.d.mu.Unlock()
	fmt.Println(event)
	return nil
}

func (a *commissionAgent) RequestConfirmation(p dbus.ObjectPath, _ uint32) *dbus.Error {
	return a.allowJustWorks(p, "RequestConfirmation", "HOGPD_JUSTWORKS_CONFIRMED")
}

func (a *commissionAgent) RequestAuthorization(p dbus.ObjectPath) *dbus.Error {
	return a.allowJustWorks(p, "RequestAuthorization", "HOGPD_JUSTWORKS_AUTHORIZED")
}

func (a *commissionAgent) AuthorizeService(p dbus.ObjectPath, _ string) *dbus.Error {
	return a.onlyPeer("AuthorizeService", p)
}

func (a *commissionAgent) DisplayPasskey(p dbus.ObjectPath, _ uint32, _ uint16) *dbus.Error {
	return a.onlyPeer("DisplayPasskey", p)
}

// RequestPasskey handles Passkey Entry. The code is either submitted through
// the 0600 FIFO, typed on stdin (so the Supervisor's app_stdin/addon_stdin
// service can deliver it when the operator has no network path to the FIFO
// or the loopback API), or read from the configured ADB target. It is never
// logged, echoed, stored or placed in argv.
func (a *commissionAgent) RequestPasskey(p dbus.ObjectPath) (uint32, *dbus.Error) {
	if a.justWorks {
		return 0, a.onlyPeer("RequestPasskey", p)
	}
	if p != a.peer {
		return 0, rejected()
	}
	wait := a.d.passkeyWait()
	if wait <= 0 {
		fmt.Println("HOGPD_PASSKEY_NOT_SUBMITTED window_expired=true")
		return 0, rejected()
	}
	fmt.Printf("HOGPD_PASSKEY_REQUIRED timeout_seconds=%d\n", int(wait/time.Second))
	cancel := a.d.beginPasskeyWait()
	var n uint32
	var err error
	switch {
	case a.adbPasskey:
		n, err = readPasskeyADB(a.d.adbTarget, wait, cancel)
	default:
		n, err = a.d.readPasskeyFIFOOrStdin(wait, cancel)
	}
	a.d.endPasskeyWait(cancel)
	if err != nil {
		fmt.Println("HOGPD_PASSKEY_NOT_SUBMITTED")
		return 0, rejected()
	}
	a.d.notePasskey()
	fmt.Println("HOGPD_PASSKEY_SUBMITTED")
	return n, nil
}

// readPasskeyFIFOOrStdin races the FIFO reader against a stdin reader and
// returns whichever delivers a valid six-digit passkey first. Both goroutines
// are cancelled as soon as one wins or the caller cancels, so a slow loser
// never outlives this call.
func (d *daemon) readPasskeyFIFOOrStdin(wait time.Duration, cancel <-chan struct{}) (uint32, error) {
	raceCancel := make(chan struct{})
	stopRace := func() {
		select {
		case <-raceCancel:
		default:
			close(raceCancel)
		}
	}
	combinedCancel := make(chan struct{})
	go func() {
		select {
		case <-cancel:
		case <-raceCancel:
		}
		close(combinedCancel)
	}()

	type result struct {
		n   uint32
		err error
	}
	results := make(chan result, 2)
	go func() {
		n, err := readPasskeyFIFOCancel(d.passkeyPath(), wait, combinedCancel)
		results <- result{n, err}
	}()
	go func() {
		n, err := d.readPasskeyStdin(wait, combinedCancel)
		results <- result{n, err}
	}()

	first := <-results
	if first.err == nil {
		stopRace()
		return first.n, nil
	}
	second := <-results
	stopRace()
	if second.err == nil {
		return second.n, nil
	}
	return 0, first.err
}

// readPasskeyStdin waits for one six-digit passkey delivered via the
// daemon's background stdin reader, so the Supervisor's app_stdin/addon_stdin
// service can submit a passkey when the operator has no network path to the
// FIFO or the loopback API. The reader goroutine (started once, lazily) is
// the only consumer of os.Stdin, so a line that times out here is not lost:
// it simply was not meant for this window and the buffered channel keeps
// only the most recent line. A malformed line never crashes or blocks the
// reader; it is just rejected.
func (d *daemon) readPasskeyStdin(timeout time.Duration, cancel <-chan struct{}) (uint32, error) {
	lines := d.ensureStdinReader()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case line, ok := <-lines:
		if !ok {
			return 0, fmt.Errorf("stdin closed")
		}
		return parseStdinPasskey(line)
	case <-cancel:
		return 0, fmt.Errorf("passkey wait cancelled")
	case <-timer.C:
		return 0, fmt.Errorf("passkey timeout")
	}
}

// ensureStdinReader starts, at most once per daemon instance, a background
// goroutine that scans os.Stdin and forwards whole lines onto stdinLines. It
// never logs a line's content.
func (d *daemon) ensureStdinReader() <-chan string {
	d.stdinMu.Lock()
	defer d.stdinMu.Unlock()
	if d.stdinLines == nil {
		d.stdinLines = make(chan string, 1)
	}
	if !d.stdinStarted {
		d.stdinStarted = true
		go stdinReaderLoop(os.Stdin, d.stdinLines)
	}
	return d.stdinLines
}

// stdinReaderLoop scans r line by line for the lifetime of the process,
// forwarding each line onto out without blocking forever on a full channel:
// a line nobody is waiting for is dropped rather than stalling future reads.
func stdinReaderLoop(r io.Reader, out chan<- string) {
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		select {
		case out <- scanner.Text():
		default:
		}
	}
	close(out)
}

// parseStdinPasskey trims the trailing newline/carriage-return/space a
// pipe-delivered line commonly carries, then requires exactly six digits.
func parseStdinPasskey(line string) (uint32, error) {
	for len(line) > 0 && (line[len(line)-1] == '\n' || line[len(line)-1] == '\r' || line[len(line)-1] == ' ') {
		line = line[:len(line)-1]
	}
	v, err := parsePasskeyDigits(line)
	if err != nil {
		return 0, err
	}
	return uint32(v), nil
}

// SubmitPasskey writes a six-digit passkey into the FIFO that RequestPasskey
// is currently blocked reading. It is how the HTTP API answers the agent:
// the add-on container has no shell to `echo` into the FIFO by hand, so this
// is the only path from outside. It only writes — it never guesses, retries
// past a closed window, or accepts anything but exactly six digits, so a
// stray or late POST cannot leave a bogus passkey sitting in the FIFO for a
// future attempt.
func (d *daemon) SubmitPasskey(pin string) *apiError {
	if _, err := parsePasskeyDigits(pin); err != nil {
		return &apiError{Status: 400, Code: "invalid_passkey", Reason: "el passkey debe ser de seis dígitos"}
	}
	d.mu.Lock()
	commissioning := d.commissioning
	fifo := d.passkeyFIFO
	pending := d.passkeyPending
	d.mu.Unlock()
	if !commissioning || fifo == "" || pending == nil {
		return &apiError{Status: 409, Code: "no_passkey_pending", Reason: "no hay ningún passkey pendiente de confirmación"}
	}
	fd, err := unix.Open(fifo, unix.O_WRONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return &apiError{Status: 409, Code: "passkey_fifo_unavailable"}
	}
	defer unix.Close(fd)
	if _, err := unix.Write(fd, []byte(pin+"\n")); err != nil {
		return &apiError{Status: 500, Code: "passkey_write_failed"}
	}
	return nil
}

// passkeyWait is the time left for an active commissioning window, capped at
// one minute. Without an active, unexpired window it returns zero. BlueZ
// blocks the pairing on this call, so it must never outlive the window.
func (d *daemon) passkeyWait() time.Duration {
	d.mu.Lock()
	if !d.commissioning || d.commissionUntil.IsZero() {
		d.mu.Unlock()
		return 0
	}
	until := d.commissionUntil
	d.mu.Unlock()
	left := time.Until(until)
	if left <= 0 {
		return 0
	}
	return min(60*time.Second, left)
}

// beginPasskeyWait registers the live wait so Cancel can abort it.
func (d *daemon) beginPasskeyWait() chan struct{} {
	ch := make(chan struct{})
	d.mu.Lock()
	d.passkeyPending = ch
	d.mu.Unlock()
	return ch
}

func (d *daemon) endPasskeyWait(ch chan struct{}) {
	d.mu.Lock()
	if d.passkeyPending == ch {
		d.passkeyPending = nil
	}
	d.mu.Unlock()
}

// cancelPendingPasskey releases a waiting RequestPasskey. BlueZ calls Cancel
// when the peer aborts the pairing; without this the FIFO read would keep the
// agent busy (and a stale passkey could land in a later attempt).
func (d *daemon) cancelPendingPasskey() {
	d.mu.Lock()
	ch := d.passkeyPending
	d.passkeyPending = nil
	d.mu.Unlock()
	if ch != nil {
		close(ch)
	}
}

func (d *daemon) passkeyPath() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.passkeyFIFO
}

// parsePasskeyDigits accepts exactly six ASCII digits. It deliberately does
// not trim, pad or repair the operator's input.
func parsePasskeyDigits(s string) (uint64, error) {
	if len(s) != 6 {
		return 0, fmt.Errorf("passkey must be six digits")
	}
	var n uint64
	for i := range s {
		if s[i] < '0' || s[i] > '9' {
			return 0, fmt.Errorf("passkey must be six digits")
		}
		n = n*10 + uint64(s[i]-'0')
	}
	return n, nil
}

// readPasskeyFIFO reads one six-digit passkey from a FIFO without blocking the
// whole process. It accepts a regular file too, which keeps it testable.
func readPasskeyFIFO(path string, timeout time.Duration) (uint32, error) {
	return readPasskeyFIFOCancel(path, timeout, nil)
}

// readPasskeyFIFOCancel is readPasskeyFIFO that also gives up as soon as the
// pairing is cancelled, so a Cancel never leaves a stale passkey wait behind.
func readPasskeyFIFOCancel(path string, timeout time.Duration, cancel <-chan struct{}) (uint32, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return 0, err
	}
	defer unix.Close(fd)
	deadline := time.Now().Add(timeout)
	buf := make([]byte, 32)
	for time.Now().Before(deadline) {
		if cancel != nil {
			select {
			case <-cancel:
				return 0, fmt.Errorf("passkey wait cancelled")
			default:
			}
		}
		n, rerr := unix.Read(fd, buf)
		if n > 0 {
			s := string(buf[:n])
			for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r' || s[len(s)-1] == ' ') {
				s = s[:len(s)-1]
			}
			v, perr := parsePasskeyDigits(s)
			if perr != nil {
				return 0, perr
			}
			return uint32(v), nil
		}
		if rerr != nil && rerr != unix.EAGAIN {
			return 0, rerr
		}
		time.Sleep(100 * time.Millisecond)
	}
	return 0, fmt.Errorf("passkey timeout")
}

const (
	pairingPasskey   = "passkey"
	pairingJustWorks = "justworks"
	pairingADB       = "adb"
)

func pairingCapability(method string) (string, error) {
	switch method {
	case "", pairingPasskey, pairingADB:
		return "KeyboardOnly", nil
	case pairingJustWorks:
		return "NoInputNoOutput", nil
	default:
		return "", fmt.Errorf("pairing-method inválido: usa passkey, justworks o adb")
	}
}

func validatePairingSettings(method, adbTarget string) error {
	if _, err := pairingCapability(method); err != nil {
		return err
	}
	if method == pairingADB {
		return validateADBTarget(adbTarget)
	}
	return nil
}

// startCommission registers the selected agent and makes the adapter pairable
// for the window. Passkey Entry creates a FIFO only in manual mode; finishCommission
// or abortCommission reverses these steps.
func (d *daemon) startCommission(until time.Time, fifo, method string) error {
	if err := validatePairingSettings(method, d.adbTarget); err != nil {
		return err
	}
	capability, _ := pairingCapability(method)
	if !until.After(time.Now()) {
		return fmt.Errorf("commissioning window already expired")
	}
	switch method {
	case pairingJustWorks, pairingADB:
		fifo = ""
	default:
		if fifo == "" {
			return fmt.Errorf("passkey fifo path empty")
		}
		if _, err := os.Lstat(fifo); err == nil {
			return fmt.Errorf("passkey fifo already exists: %s", fifo)
		}
		if err := unix.Mkfifo(fifo, 0o600); err != nil {
			return fmt.Errorf("mkfifo: %w", err)
		}
	}
	atStart := d.currentBonded()
	d.mu.Lock()
	d.commissioning = true
	d.commissionUntil = until
	d.passkeyFIFO = fifo
	d.pairSeen = false
	d.bondedAtStart = atStart
	d.passkeyPending = nil
	d.mu.Unlock()

	agent := &commissionAgent{d: d, peer: d.peer, justWorks: method == pairingJustWorks, adbPasskey: method == pairingADB}
	if err := d.c.Export(agent, commissionAgentPath, "org.bluez.Agent1"); err != nil {
		d.abortCommission()
		return fmt.Errorf("export agent: %w", err)
	}
	am := d.c.Object("org.bluez", "/org/bluez")
	if err := am.Call("org.bluez.AgentManager1.RegisterAgent", 0, commissionAgentPath, capability).Err; err != nil {
		d.abortCommission()
		return fmt.Errorf("register agent: %w", err)
	}
	if err := am.Call("org.bluez.AgentManager1.RequestDefaultAgent", 0, commissionAgentPath).Err; err != nil {
		d.abortCommission()
		return fmt.Errorf("default agent: %w", err)
	}
	if err := d.setPairable(true); err != nil {
		d.abortCommission()
		return fmt.Errorf("pairable: %w", err)
	}
	fmt.Printf("HOGPD_COMMISSIONING_WINDOW seconds=%d peer_only=true agent=%s\n",
		int(time.Until(until).Seconds()), capability)
	return nil
}

func (d *daemon) setPairable(want bool) error {
	adapter := d.c.Object("org.bluez", "/org/bluez/hci0")
	var current bool
	if err := adapter.Call("org.freedesktop.DBus.Properties.Get", 0,
		"org.bluez.Adapter1", "Pairable").Store(&current); err != nil {
		return err
	}
	if current == want {
		return nil
	}
	if err := adapter.Call("org.freedesktop.DBus.Properties.Set", 0,
		"org.bluez.Adapter1", "Pairable", dbus.MakeVariant(want)).Err; err != nil {
		return err
	}
	if want {
		d.mu.Lock()
		d.pairableChanged = true
		d.mu.Unlock()
	}
	return nil
}

// notePasskey records that the operator submitted a passkey.
// It does not imply the bond exists yet; commissionCheck waits for BlueZ.
func (d *daemon) notePasskey() {
	d.mu.Lock()
	d.pairSeen = true
	d.mu.Unlock()
}

// currentBonded reads the bond state before the window opens. An unreadable
// state falls back to the cached view instead of inventing a bond, and an
// unreadable BlueZ is never treated as "no prior bond" for security purposes
// past this point: commissionCheck still needs BlueZ to report bonded.
func (d *daemon) currentBonded() bool {
	if d.facts == nil && d.c == nil {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.bonded
	}
	if b, _, _, err := d.peerFacts(); err == nil {
		return b
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.bonded
}

// commissionOutcome decides whether the window ends and why. A bond that was
// already present when the window opened is not evidence that this attempt
// succeeded: the peer can still hold no key (the real 2026-11-27 asymmetry),
// so the window stays open until its deadline rather than closing on a stale
// bond while Android is mid-pairing.
func commissionOutcome(active, pairSeen, bonded, bondedAtStart bool, until, now time.Time) string {
	if !active {
		return ""
	}
	if pairSeen && bonded && !bondedAtStart {
		return "bonded"
	}
	if !now.Before(until) {
		return "timeout"
	}
	return ""
}

// commissionCheck ends the window when the accepted pairing produces a bond
// or the deadline expires. The daemon keeps running either way.
func (d *daemon) commissionCheck() {
	d.mu.Lock()
	active := d.commissioning
	until := d.commissionUntil
	pairSeen := d.pairSeen
	bonded := d.bonded
	bondedAtStart := d.bondedAtStart
	d.mu.Unlock()
	switch commissionOutcome(active, pairSeen, bonded, bondedAtStart, until, time.Now()) {
	case "bonded":
		d.finishCommission("bonded")
	case "timeout":
		d.finishCommission("timeout")
	}
}

// finishCommission restores the adapter and removes the agent/FIFO exactly
// once. It never touches bond storage.
func (d *daemon) finishCommission(reason string) {
	d.mu.Lock()
	if !d.commissioning {
		d.mu.Unlock()
		return
	}
	d.commissioning = false
	changed := d.pairableChanged
	d.pairableChanged = false
	fifo := d.passkeyFIFO
	d.passkeyFIFO = ""
	bonded := d.bonded
	pending := d.passkeyPending
	d.passkeyPending = nil
	d.mu.Unlock()

	am := d.c.Object("org.bluez", "/org/bluez")
	_ = am.Call("org.bluez.AgentManager1.UnregisterAgent", 0, commissionAgentPath).Err
	if changed {
		if err := d.setPairable(false); err != nil {
			fmt.Println("HOGPD_COMMISSION_PAIRABLE_RESTORE_FAILED")
		}
	}
	if fifo != "" {
		_ = os.Remove(fifo)
	}
	if pending != nil {
		close(pending)
	}
	fmt.Printf("HOGPD_COMMISSION_END reason=%s bonded=%v\n", reason, bonded)
}

// abortCommission reverses a partially started window without logging a
// normal end reason.
func (d *daemon) abortCommission() {
	d.mu.Lock()
	changed := d.pairableChanged
	d.pairableChanged = false
	fifo := d.passkeyFIFO
	d.passkeyFIFO = ""
	d.commissioning = false
	d.mu.Unlock()
	am := d.c.Object("org.bluez", "/org/bluez")
	_ = am.Call("org.bluez.AgentManager1.UnregisterAgent", 0, commissionAgentPath).Err
	if changed {
		_ = d.setPairable(false)
	}
	if fifo != "" {
		_ = os.Remove(fifo)
	}
}
