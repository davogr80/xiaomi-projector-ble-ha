package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

// Commissioning is an explicit, time-bounded exception to the daemon's
// "bond required" rule. It never removes bonds on its own. Passkey Entry is
// the default. Opt-in JustWorks allows an unauthenticated bond, limited by
// the configured peer MAC and the duration of the window. The GATT
// application registered by runDaemon stays alive across the window and
// after the bond is confirmed. The ONE exception to "never removes bonds" in
// this whole codebase is maybeAutoRecoverStaleBond (daemon_autorebond.go),
// opt-in via --auto-rebond, which calls StartCommission AFTER removing a
// bond it has independent storm evidence against.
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
//
// In ADB mode the FIFO route stays open for the whole wait: the field log of
// 2026-11-28 shows the projector displaying the PIN while `adb connect` from
// the add-on was offline, so a failed ADB transport must degrade to "operator
// delivers the code the screen shows", never to a silently unusable window.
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
	var source string
	var err error
	if a.adbPasskey {
		n, source, err = a.d.readPasskeyADBOrLocal(wait, cancel)
	} else {
		n, source, err = a.d.readPasskeyFIFOOrStdinSource(wait, cancel)
	}
	a.d.endPasskeyWait(cancel)
	if err != nil {
		fmt.Println("HOGPD_PASSKEY_NOT_SUBMITTED")
		return 0, rejected()
	}
	a.d.notePasskey()
	// Which route actually delivered the code is the evidence the operator
	// needs; the value itself is never part of it.
	fmt.Printf("HOGPD_PASSKEY_SOURCE source=%s\n", source)
	fmt.Println("HOGPD_PASSKEY_SUBMITTED")
	return n, nil
}

// passkeyReader is one concurrent delivery route for the passkey.
type passkeyReader struct {
	name string
	read func(time.Duration, <-chan struct{}) (uint32, error)
}

// racePasskeyReaders runs every reader concurrently under one shared cancel
// and returns the first valid six-digit code together with the name of the
// route that produced it. Every reader is cancelled as soon as one wins, so a
// slow loser never outlives the wait (and never steals a later window's line).
func racePasskeyReaders(wait time.Duration, cancel <-chan struct{}, readers ...passkeyReader) (uint32, string, error) {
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
		n      uint32
		source string
		err    error
	}
	results := make(chan result, len(readers))
	for _, r := range readers {
		r := r
		go func() {
			n, err := r.read(wait, combinedCancel)
			results <- result{n, r.name, err}
		}()
	}
	var firstErr error
	for i := 0; i < len(readers); i++ {
		res := <-results
		if res.err == nil {
			stopRace()
			// Let the losers observe the cancellation before returning, so no
			// reader is still touching shared state when the caller moves on
			// (and a late line cannot be consumed in a later window). Bounded:
			// a killed adb or the 100 ms FIFO poll return well inside this.
			pending := len(readers) - i - 1
			drained := make(chan struct{})
			go func() {
				for n := 0; n < pending; n++ {
					<-results
				}
				close(drained)
			}()
			select {
			case <-drained:
			case <-time.After(250 * time.Millisecond):
			}
			return res.n, res.source, nil
		}
		if firstErr == nil {
			firstErr = res.err
		}
	}
	stopRace()
	return 0, "", firstErr
}

// readPasskeyFIFOOrStdin races the FIFO reader against a stdin reader and
// returns whichever delivers a valid six-digit passkey first. Both goroutines
// are cancelled as soon as one wins or the caller cancels, so a slow loser
// never outlives this call.
func (d *daemon) readPasskeyFIFOOrStdin(wait time.Duration, cancel <-chan struct{}) (uint32, error) {
	n, _, err := d.readPasskeyFIFOOrStdinSource(wait, cancel)
	return n, err
}

func (d *daemon) readPasskeyFIFOOrStdinSource(wait time.Duration, cancel <-chan struct{}) (uint32, string, error) {
	return racePasskeyReaders(wait, cancel,
		passkeyReader{"fifo", func(w time.Duration, c <-chan struct{}) (uint32, error) {
			return readPasskeyFIFOCancel(d.passkeyPath(), w, c)
		}},
		passkeyReader{"stdin", d.readPasskeyStdin},
	)
}

// readPasskeyADBOrLocal is the ADB-mode race: the automatic screen reader
// first, plus the same 0600 FIFO /commission/pin already uses when the window
// has one. ADB is a convenience, not the authorization boundary (the peer MAC
// is), so a failed `adb connect` must not consume the whole window while the
// projector is showing a PIN. No new route is added here: stdin stays a
// passkey-mode route only.
func (d *daemon) readPasskeyADBOrLocal(wait time.Duration, cancel <-chan struct{}) (uint32, string, error) {
	return racePasskeyReaders(wait, cancel,
		passkeyReader{"adb", func(w time.Duration, c <-chan struct{}) (uint32, error) {
			return readPasskeyADB(d.adbTarget, w, c)
		}},
		passkeyReader{"fifo", func(w time.Duration, c <-chan struct{}) (uint32, error) {
			return readPasskeyFIFOCancel(d.passkeyPath(), w, c)
		}},
	)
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
	n, err := readPasskeyLines(lines, timeout, cancel)
	if errors.Is(err, errStdinClosed) && d.noteStdinClosed() {
		// A closed stdin is the exact evidence that the Supervisor's
		// app_stdin route cannot reach this process (an s6 service does not
		// inherit the container's stdin). Logged once, never with content.
		fmt.Println("HOGPD_STDIN_UNAVAILABLE reason=eof")
	}
	return n, err
}

var errStdinClosed = errors.New("stdin closed")

// readPasskeyLines waits for one six-digit passkey line delivered by a shared,
// single-consumer reader (a daemon goroutine or the alternative launcher's
// feed). Keeping the wait here means both callers share the same timeout,
// cancellation and parsing contract; a malformed line is rejected, never
// dropped into a later window.
func readPasskeyLines(lines <-chan string, timeout time.Duration, cancel <-chan struct{}) (uint32, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case line, ok := <-lines:
		if !ok {
			return 0, errStdinClosed
		}
		return parseStdinPasskey(line)
	case <-cancel:
		return 0, errors.New("passkey wait cancelled")
	case <-timer.C:
		return 0, errors.New("passkey timeout")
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

// noteStdinClosed reports true only the first time a closed stdin is seen, so
// the diagnostic does not repeat on every commissioning attempt.
func (d *daemon) noteStdinClosed() bool {
	d.stdinMu.Lock()
	defer d.stdinMu.Unlock()
	if d.stdinClosed {
		return false
	}
	d.stdinClosed = true
	return true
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
	return passkeyWaitRemaining(until, time.Now())
}

// passkeyWaitRemaining is the shared wait policy of a passkey window: never
// past the window deadline and never longer than one minute. BlueZ blocks the
// pairing on RequestPasskey, so both the daemon and the alternative launcher
// derive their budget from this one function.
func passkeyWaitRemaining(until, now time.Time) time.Duration {
	left := until.Sub(now)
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

// ensurePasskeyFIFO creates the 0600 FIFO of a manual window. ADB mode treats
// it as best-effort: the automatic screen read is the primary route there, and
// a FIFO that cannot be created must not abort a window the projector is
// already showing a PIN for (the API route is simply unavailable, and the ADB
// reader keeps polling). Any other method keeps the strict contract: no path
// or an existing path is an error.
func ensurePasskeyFIFO(method, fifo string) (string, error) {
	if method == pairingJustWorks {
		return "", nil
	}
	if method == pairingADB && fifo == "" {
		return "", nil
	}
	if fifo == "" {
		return "", fmt.Errorf("passkey fifo path empty")
	}
	if _, err := os.Lstat(fifo); err == nil {
		if method == pairingADB {
			// A stale path from a previous run is left untouched; the adb and
			// stdin readers do not depend on it.
			return "", nil
		}
		return "", fmt.Errorf("passkey fifo already exists: %s", fifo)
	}
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		if method == pairingADB {
			fmt.Printf("HOGPD_PASSKEY_FIFO_UNAVAILABLE detail=%q\n", adbSanitize(err.Error()))
			return "", nil
		}
		return "", fmt.Errorf("mkfifo: %w", err)
	}
	return fifo, nil
}

// startCommission is the startup-path entry point. It acquires the very same
// reservation as the hot API and never adopts one held by another caller.
func (d *daemon) startCommission(until time.Time, fifo, method string) error {
	if err := d.reserveCommissionStart(time.Now()); err != nil {
		return fmt.Errorf("reservar comision: %s", err.Reason)
	}
	defer d.releaseCommissionStart()
	return d.startCommissionReserved(until, fifo, method)
}

// startCommissionReserved registers the selected agent and makes the adapter
// pairable for the window. The caller MUST hold the reservation for the whole
// call: the 1 s supervisor must not close a window whose D-Bus registration is
// still in progress. Passkey Entry creates a FIFO only in manual mode;
// finishCommission or abortCommission reverses these steps.
func (d *daemon) startCommissionReserved(until time.Time, fifo, method string) error {
	if err := validatePairingSettings(method, d.adbTarget); err != nil {
		return err
	}
	capability, _ := pairingCapability(method)
	if !until.After(time.Now()) {
		return fmt.Errorf("commissioning window already expired")
	}
	var err error
	if fifo, err = ensurePasskeyFIFO(method, fifo); err != nil {
		return err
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
	var perr error
	for attempt := 0; attempt < 6; attempt++ {
		if perr = d.setPairable(true); perr == nil {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if perr != nil {
		d.abortCommission()
		return fmt.Errorf("pairable: %T %v", perr, perr)
	}
	fmt.Printf("HOGPD_COMMISSIONING_WINDOW seconds=%d peer_only=true agent=%s\n",
		int(time.Until(until).Seconds()), capability)
	return nil
}

// reserveCommissionStart grants exactly one caller the right to open a window.
// An expired window that the 1 s supervisor has not cleaned up yet is still an
// active agent: refuse it without resetting state, agent or deadline.
func (d *daemon) reserveCommissionStart(now time.Time) *apiError {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.commissionStarting {
		return notReady("commissioning_starting")
	}
	if d.commissioning {
		if now.Before(d.commissionUntil) {
			return notReady("commissioning_active")
		}
		return notReady("commissioning_expired_pending_cleanup")
	}
	d.commissionStarting = true
	return nil
}

func (d *daemon) releaseCommissionStart() {
	d.mu.Lock()
	d.commissionStarting = false
	d.mu.Unlock()
}

// StartCommission implements the hot API route. Like the startup path it
// acquires its own reservation and calls the helper that assumes it; it never
// adopts a reservation held by the other route. One agent, one bounded Pairable
// window, no bond writes. The reservation is released on both success and
// failure; a failed start has already been rolled back by abortCommission.
func (d *daemon) StartCommission(method string, window time.Duration) *apiError {
	if err := validatePairingSettings(method, d.adbTarget); err != nil {
		return &apiError{Status: 400, Code: "invalid_pairing_method", Reason: adbSanitize(err.Error())}
	}
	if err := d.reserveCommissionStart(time.Now()); err != nil {
		return err
	}
	defer d.releaseCommissionStart()
	d.mu.Lock()
	fifo := d.passkeyFIFOPath
	d.mu.Unlock()
	if err := d.startCommissionReserved(time.Now().Add(window), fifo, method); err != nil {
		return &apiError{Status: 500, Code: "commission_start_failed", Reason: adbSanitize(err.Error())}
	}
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
	if d.commissionStarting {
		// startCommission has marked the window open but has not finished
		// exporting/registering the agent or setting Pairable yet.
		d.mu.Unlock()
		return
	}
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
