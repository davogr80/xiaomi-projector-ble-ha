package main

// Portable half of the original pair/daemon entry point: D-Bus value helpers,
// the pairing agent used by the legacy modes, path/key parsing and the key
// probe windows. None of this needs Bluetooth headers, so it compiles on every
// platform and is covered by the race-tested suite. The Linux-only main() and
// HCI/MGMT socket code live in hci_linux.go; hci_stub.go keeps the same
// signatures on other platforms.

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
)

type props map[string]dbus.Variant

// modeDuration keeps the validated advertising window in one portable place so
// it can be unit-tested without Bluetooth hardware. The pair window must match
// the offline RUN timeout (165s).
func modeDuration(mode string) time.Duration {
	switch mode {
	case "pair", "pair-power", "pair-keys":
		return 150 * time.Second
	case "keys":
		return 180 * time.Second
	default:
		return 110 * time.Second
	}
}

func pairSignalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

func waitPairWindow(ctx context.Context, duration time.Duration) {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

type objects map[dbus.ObjectPath]map[string]props

func (o objects) GetManagedObjects() (objects, *dbus.Error)        { return o, nil }
func (p props) GetAll(string) (props, *dbus.Error)                 { return p, nil }
func (p props) Get(_ string, n string) (dbus.Variant, *dbus.Error) { return p[n], nil }
func (p props) Release() *dbus.Error                               { return nil }

type val []byte

func (v val) ReadValue(map[string]dbus.Variant) ([]byte, *dbus.Error) { return v, nil }
func (v val) StartNotify() *dbus.Error                                { return nil }
func (v val) StopNotify() *dbus.Error                                 { return nil }

type pairAgent struct {
	peer dbus.ObjectPath
	mu   sync.Mutex

	cancel chan struct{}
	feed   *passkeyFeed
	wait   func() time.Duration

	passkeySeen bool
}

// newPairAgent is the alternative launcher's Agent1. It shares the daemon's
// passkey budget (never past the window, at most one minute) and its
// single-consumer stdin feed, so a repeated RequestPasskey inside the same
// window can still be answered.
func newPairAgent(peer dbus.ObjectPath, until time.Time) *pairAgent {
	return &pairAgent{
		peer: peer,
		feed: newPasskeyFeed(os.Stdin),
		wait: func() time.Duration { return passkeyWaitRemaining(until, time.Now()) },
	}
}

func (*pairAgent) Release() *dbus.Error { return nil }
func (a *pairAgent) Cancel() *dbus.Error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cancel != nil {
		close(a.cancel)
		a.cancel = nil
	}
	fmt.Println("AGENT Cancel")
	return nil
}
func (a *pairAgent) observe(kind string, d dbus.ObjectPath) *dbus.Error {
	fmt.Println("AGENT_OBSERVE peer_match=" + fmt.Sprint(d == a.peer))

	if d == a.peer {
		fmt.Printf("AGENT Xiaomi method=%s (sin autorizar)\n", kind)
	}
	return dbus.NewError("org.bluez.Error.Rejected", nil)
}
func (a *pairAgent) RequestPinCode(d dbus.ObjectPath) (string, *dbus.Error) {
	return "", a.observe("RequestPinCode", d)
}
func (a *pairAgent) DisplayPinCode(d dbus.ObjectPath, _ string) *dbus.Error {
	return a.observe("DisplayPinCode", d)
}

// submitted reports whether a six-digit code was accepted by this window. The
// bond cycle uses it exactly like the daemon does: a bond that appears without
// our passkey having been submitted is not treated as this window's success.
func (a *pairAgent) submitted() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.passkeySeen
}

// RequestPasskey mirrors commissionAgent.RequestPasskey for the launcher: only
// the configured peer, only while the window is open, reading the code from the
// shared stdin feed. Every attempt inside the window is allowed, because the
// projector may send a second Pairing Request after a timeout.
func (a *pairAgent) RequestPasskey(d dbus.ObjectPath) (uint32, *dbus.Error) {
	reject := dbus.NewError("org.bluez.Error.Rejected", nil)
	if d != a.peer {
		fmt.Println("AGENT_REQUEST_PASSKEY peer_match=false")
		return 0, reject
	}
	fmt.Println("AGENT_REQUEST_PASSKEY peer_match=true")
	wait := time.Duration(0)
	if a.wait != nil {
		wait = a.wait()
	}
	if wait <= 0 {
		fmt.Println("AGENT_REQUEST_PASSKEY window_expired=true")
		fmt.Println("LOCAL_PASSKEY_NOT_SUBMITTED")
		return 0, reject
	}
	cancel := make(chan struct{})
	a.mu.Lock()
	if a.cancel != nil {
		close(a.cancel)
	}
	a.cancel = cancel
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		if a.cancel == cancel {
			a.cancel = nil
		}
		a.mu.Unlock()
	}()
	feed := a.feed
	if feed == nil {
		feed = newPasskeyFeed(os.Stdin)
	}
	fmt.Println("LOCAL_PASSKEY_REQUIRED")
	n, err := feed.read(wait, cancel)
	if err != nil {
		fmt.Println("LOCAL_PASSKEY_NOT_SUBMITTED")
		return 0, reject
	}
	a.mu.Lock()
	a.passkeySeen = true
	a.mu.Unlock()
	fmt.Println("LOCAL_PASSKEY_SUBMITTED")
	return n, nil
}
func (a *pairAgent) DisplayPasskey(d dbus.ObjectPath, _ uint32, _ uint16) *dbus.Error {
	return a.observe("DisplayPasskey", d)
}
func (a *pairAgent) RequestConfirmation(d dbus.ObjectPath, _ uint32) *dbus.Error {
	return a.observe("RequestConfirmation", d)
}
func (a *pairAgent) RequestAuthorization(d dbus.ObjectPath) *dbus.Error {
	return a.observe("RequestAuthorization", d)
}
func (a *pairAgent) AuthorizeService(d dbus.ObjectPath, _ string) *dbus.Error {
	return a.observe("AuthorizeService", d)
}

func peerPath(s string) (dbus.ObjectPath, error) {
	a, e := net.ParseMAC(s)
	if e != nil || len(a) != 6 || len(s) != 17 || strings.Count(s, ":") != 5 {
		return "", fmt.Errorf("define XIAOMI_BLE_PEER como dirección Bluetooth de seis octetos separados por dos puntos")
	}
	return dbus.ObjectPath("/org/bluez/hci0/dev_" + strings.ReplaceAll(strings.ToUpper(a.String()), ":", "_")), nil
}
func parsePasskey(s string) (uint64, error) {
	if len(s) == 6 {
		for i := range s {
			if s[i] < '0' || s[i] > '9' {
				return 0, fmt.Errorf("entrada inválida")
			}
		}
		return strconv.ParseUint(s, 10, 32)
	}
	return 0, fmt.Errorf("entrada inválida")
}

func runPowerWindow(c *dbus.Conn, ch dbus.ObjectPath, peer dbus.ObjectPath, r *arrowReport, duration time.Duration) {
	eligible := func() bool {
		if !r.subscribed.Load() {
			return false
		}
		all, err := bluezObjects(c)
		if err != nil {
			return false
		}
		var connected []string
		for path, ifaces := range all {
			if ifaces["org.bluez.Device1"]["Connected"].Value() == true {
				connected = append(connected, string(path))
			}
		}
		d := all[peer]["org.bluez.Device1"]
		return arrowAllowed(r.subscribed.Load(), d["Paired"].Value() == true && d["Bonded"].Value() == true, string(peer), connected)
	}
	until := time.Now().Add(duration)
	for time.Now().Before(until) {
		if !eligible() {
			time.Sleep(250 * time.Millisecond)
			continue
		}
		fmt.Println("POWER_READY_CHECK_AWAKE")
		armed := make(chan bool, 1)
		go func() { s := bufio.NewScanner(os.Stdin); armed <- s.Scan() && s.Text() == "POWER_AWAKE_VERIFIED" }()
		select {
		case ok := <-armed:
			if !ok || !eligible() {
				fmt.Println("POWER_NOT_SENT_GATE_CHANGED")
				return
			}
		case <-time.After(6 * time.Second):
			fmt.Println("POWER_NOT_SENT_NO_AWAKE_CONFIRMATION")
			return
		}
		fmt.Println("POWER_PRESS_ATTEMPTED")
		err := keyboardReportTracked(0x66, func(v []byte) error {
			return c.Emit(ch, "org.freedesktop.DBus.Properties.PropertiesChanged", "org.bluez.GattCharacteristic1", map[string]dbus.Variant{"Value": dbus.MakeVariant(v)}, []string{})
		}, func() { time.Sleep(125 * time.Millisecond) }, func() { fmt.Println("POWER_PRESS_ACCEPTED") })
		if err != nil {
			fmt.Println("POWER_EMIT_ERROR")
		} else {
			fmt.Println("POWER_SIGNAL_EMITTED")
		}
		// Give BlueZ time to process the release and allow the observed link to settle.
		time.Sleep(8 * time.Second)
		return
	}
	fmt.Println("POWER_NOT_SENT_NO_ELIGIBLE_SUBSCRIPTION")
}

func runPowerProbe(c *dbus.Conn, ch dbus.ObjectPath, peer dbus.ObjectPath, r *arrowReport, obs *linkObserver, duration time.Duration, wait time.Duration) {
	start := time.Now()
	deadline := start.Add(wait)
	var subGen uint64
	subscribed := false
	for time.Now().Before(deadline) {
		if r.subscribed.Load() {
			if obs != nil {
				subGen = obs.snapshot().generation
			}
			subscribed = true
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if !subscribed {
		fmt.Println("POWER_PROBE_NO_SUBSCRIPTION")
		return
	}
	if obs == nil || !linkOK(obs.snapshot(), subGen, r.subscribed.Load()) {
		fmt.Println("POWER_PROBE_LINK_DOWN")
		return
	}
	fmt.Println("POWER_PROBE_SUBSCRIBED")
	time.Sleep(1500 * time.Millisecond)
	if obs == nil || !linkOK(obs.snapshot(), subGen, r.subscribed.Load()) {
		fmt.Println("POWER_LINK_DROPPED_BEFORE_SEND")
		return
	}
	fmt.Println("POWER_PRESS_ATTEMPTED")
	err := keyboardReportTracked(0x66, func(v []byte) error {
		return c.Emit(ch, "org.freedesktop.DBus.Properties.PropertiesChanged", "org.bluez.GattCharacteristic1", map[string]dbus.Variant{"Value": dbus.MakeVariant(v)}, []string{})
	}, func() { time.Sleep(125 * time.Millisecond) }, func() { fmt.Printf("POWER_PRESS_ACCEPTED gen=%d\n", subGen) })
	if err != nil {
		fmt.Println("POWER_EMIT_ERROR")
	} else {
		fmt.Println("POWER_SIGNAL_EMITTED")
	}
	if rest := duration - time.Since(start); rest > 0 {
		time.Sleep(rest)
	}
	fmt.Println("POWER_PROBE_DONE")
}

func runArrowWindow(c *dbus.Conn, ch dbus.ObjectPath, peer dbus.ObjectPath, r *arrowReport, duration time.Duration) {
	until := time.Now().Add(duration)
	sent := false
	for time.Now().Before(until) {
		if !sent && r.subscribed.Load() {
			all, e := bluezObjects(c)
			if e != nil {
				fmt.Printf("ARROW_ABORTED: no se pudo leer BlueZ: %v\n", e)
				return
			}
			var peers []string
			for path, ifaces := range all {
				if ifaces["org.bluez.Device1"]["Connected"].Value() == true {
					peers = append(peers, string(path))
				}
			}
			d := all[peer]["org.bluez.Device1"]
			if arrowAllowed(r.subscribed.Load(), d["Paired"].Value() == true && d["Bonded"].Value() == true, string(peer), peers) {
				// One attempt, even if a signal fails. This does not claim receipt by Android.
				sent = true
				e := arrowRight(func(v []byte) error {
					return c.Emit(ch, "org.freedesktop.DBus.Properties.PropertiesChanged", "org.bluez.GattCharacteristic1", map[string]dbus.Variant{"Value": dbus.MakeVariant(v)}, []string{})
				}, func() { time.Sleep(125 * time.Millisecond) })
				if e != nil {
					fmt.Println("ARROW_SIGNAL_FAILED")
				} else {
					fmt.Println("ARROW_SIGNAL_EMITTED (recepción Android sin verificar)")
				}
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	if !sent {
		fmt.Println("ARROW_NOT_SENT: falta suscripción activa, vínculo o destinatario único")
	}
}

type pnpValue struct {
	peer  dbus.ObjectPath
	trace bool
}

func (p pnpValue) ReadValue(opts map[string]dbus.Variant) ([]byte, *dbus.Error) {
	if p.trace && opts["device"].Value() == p.peer {
		fmt.Printf("PNP_READ %d peer=Xiaomi\n", time.Now().UnixMilli())
	}
	return []byte{2, 0x17, 0x27, 0xb8, 0x32, 0x16, 0x10}, nil
}

var liveLink *linkObserver

// Secuencia de teclas inofensiva para verificar que el mando llega a Android:
// derecha, izquierda, abajo, arriba y aceptar, cada una pulsada y soltada con
// una pausa. No envía Power ni ninguna tecla con efecto irreversible.
func runKeysWindow(c *dbus.Conn, ch dbus.ObjectPath, r *arrowReport, obs *linkObserver, duration, subWait time.Duration) {
	var subGen uint64
	deadline := time.Now().Add(subWait)
	for time.Now().Before(deadline) {
		if r.subscribed.Load() {
			if obs != nil {
				subGen = obs.snapshot().generation
			}
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if !r.subscribed.Load() {
		fmt.Println("KEYS_NO_SUBSCRIPTION")
		return
	}
	if obs == nil || !linkOK(obs.snapshot(), subGen, r.subscribed.Load()) {
		fmt.Println("KEYS_LINK_DOWN")
		return
	}
	fmt.Println("KEYS_SUBSCRIBED")
	emit := func(v []byte) error {
		return c.Emit(ch, "org.freedesktop.DBus.Properties.PropertiesChanged", "org.bluez.GattCharacteristic1", map[string]dbus.Variant{"Value": dbus.MakeVariant(v)}, []string{})
	}
	wait := func() { time.Sleep(200 * time.Millisecond) }
	longPress := func() { time.Sleep(1500 * time.Millisecond) }
	for _, k := range []struct {
		name  string
		usage byte
		wait  func()
	}{
		{"RIGHT", 0x4f, wait}, {"LEFT", 0x50, wait}, {"DOWN", 0x51, wait}, {"UP", 0x52, wait},
		{"SELECT", 0x28, wait}, {"VOL_UP", 0x80, wait}, {"VOL_DOWN", 0x81, wait},
		// El mando original envía KEY_COMPOSE (visto con getevent, ~1.1 s de
		// sujeción) para Menú, que corresponde a HID 0x65 ("Keyboard
		// Application"), no a 0x76 ("Keyboard Menu", que mapea a KEY_PROPS).
		{"MENU_LONG", 0x65, longPress},
	} {
		// Igual que en Power: la conexión y la suscripción deben seguir
		// siendo las mismas de cuando se armó, justo antes de cada tecla,
		// no solo al principio de la secuencia. Un intento por tecla.
		if obs != nil && !linkOK(obs.snapshot(), subGen, r.subscribed.Load()) {
			fmt.Println("KEYS_LINK_CHANGED_STOPPING")
			return
		}
		if !r.subscribed.Load() {
			fmt.Println("KEYS_UNSUBSCRIBED_STOPPING")
			return
		}
		if err := keyboardReport(k.usage, emit, k.wait); err != nil {
			fmt.Println("KEY_EMIT_ERROR", k.name)
			return
		}
		fmt.Println("KEY_SENT", k.name)
		time.Sleep(900 * time.Millisecond)
	}
	fmt.Println("KEYS_DONE")
}
