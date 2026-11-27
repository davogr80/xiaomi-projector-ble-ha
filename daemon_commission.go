package main

import (
	"fmt"
	"os"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

// Commissioning is an explicit, time-bounded exception to the daemon's
// "bond required" rule. It is limited to the one configured peer, never
// removes bonds, never uses JustWorks and is driven only by a passkey the
// operator submits locally. The GATT application registered by runDaemon stays
// alive across the whole window, so the same process becomes the permanent
// daemon once the bond is confirmed.
const commissionAgentPath = dbus.ObjectPath("/hogpd/agent")

type commissionAgent struct {
	d    *daemon
	peer dbus.ObjectPath
}

func rejected() *dbus.Error { return dbus.NewError("org.bluez.Error.Rejected", nil) }

func (a *commissionAgent) Release() *dbus.Error { return nil }

func (a *commissionAgent) Cancel() *dbus.Error {
	fmt.Println("HOGPD_COMMISSION_CANCELLED")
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

// RequestConfirmation is where a blind "yes" would turn numeric comparison or
// JustWorks into an unauthenticated bond. It is always rejected.
func (a *commissionAgent) RequestConfirmation(p dbus.ObjectPath, _ uint32) *dbus.Error {
	return a.onlyPeer("RequestConfirmation", p)
}

func (a *commissionAgent) RequestAuthorization(p dbus.ObjectPath) *dbus.Error {
	return a.onlyPeer("RequestAuthorization", p)
}

func (a *commissionAgent) AuthorizeService(p dbus.ObjectPath, _ string) *dbus.Error {
	return a.onlyPeer("AuthorizeService", p)
}

func (a *commissionAgent) DisplayPasskey(p dbus.ObjectPath, _ uint32, _ uint16) *dbus.Error {
	return a.onlyPeer("DisplayPasskey", p)
}

// RequestPasskey is the only accepted method: the TV shows a six-digit code
// and the operator submits it through the 0600 FIFO. The value is never
// logged, echoed, stored or placed in argv.
func (a *commissionAgent) RequestPasskey(p dbus.ObjectPath) (uint32, *dbus.Error) {
	if p != a.peer {
		return 0, rejected()
	}
	fmt.Println("HOGPD_PASSKEY_REQUIRED timeout_seconds=60")
	n, err := readPasskeyFIFO(a.d.passkeyFIFO, 60*time.Second)
	if err != nil {
		fmt.Println("HOGPD_PASSKEY_NOT_SUBMITTED")
		return 0, rejected()
	}
	a.d.notePasskey()
	fmt.Println("HOGPD_PASSKEY_SUBMITTED")
	return n, nil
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
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return 0, err
	}
	defer unix.Close(fd)
	deadline := time.Now().Add(timeout)
	buf := make([]byte, 32)
	for time.Now().Before(deadline) {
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

// startCommission creates the FIFO, makes the adapter pairable for the window
// and registers the KeyboardOnly agent. Every step is reversed by
// finishCommission, including on partial failure.
func (d *daemon) startCommission(until time.Time, fifo string) error {
	if fifo == "" {
		return fmt.Errorf("passkey fifo path empty")
	}
	if !until.After(time.Now()) {
		return fmt.Errorf("commissioning window already expired")
	}
	if _, err := os.Lstat(fifo); err == nil {
		return fmt.Errorf("passkey fifo already exists: %s", fifo)
	}
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		return fmt.Errorf("mkfifo: %w", err)
	}
	d.mu.Lock()
	d.commissioning = true
	d.commissionUntil = until
	d.passkeyFIFO = fifo
	d.pairSeen = false
	d.mu.Unlock()

	agent := &commissionAgent{d: d, peer: d.peer}
	if err := d.c.Export(agent, commissionAgentPath, "org.bluez.Agent1"); err != nil {
		d.abortCommission()
		return fmt.Errorf("export agent: %w", err)
	}
	am := d.c.Object("org.bluez", "/org/bluez")
	if err := am.Call("org.bluez.AgentManager1.RegisterAgent", 0, commissionAgentPath, "KeyboardOnly").Err; err != nil {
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
	fmt.Printf("HOGPD_COMMISSIONING_WINDOW seconds=%d peer_only=true agent=KeyboardOnly\n",
		int(time.Until(until).Seconds()))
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

// notePasskey records that the operator answered the only accepted method.
// It does not imply the bond exists yet; commissionCheck waits for BlueZ.
func (d *daemon) notePasskey() {
	d.mu.Lock()
	d.pairSeen = true
	d.mu.Unlock()
}

// commissionCheck ends the window on the first confirmed bond after a passkey,
// or on deadline. The daemon keeps running either way.
func (d *daemon) commissionCheck() {
	d.mu.Lock()
	active := d.commissioning
	until := d.commissionUntil
	pairSeen := d.pairSeen
	bonded := d.bonded
	d.mu.Unlock()
	if !active {
		return
	}
	if pairSeen && bonded {
		d.finishCommission("bonded")
		return
	}
	if time.Now().After(until) {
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
