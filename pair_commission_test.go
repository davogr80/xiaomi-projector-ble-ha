package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// Contract: the launcher's pairing window must ask for the PIN the same way
// the daemon does. KeyboardDisplay is what the old pair mode registered, and
// BlueZ may answer it with confirmation instead of RequestPasskey.
func TestPairAgentCapabilityIsTheDaemonPasskeyCapability(t *testing.T) {
	want, err := pairingCapability(pairingPasskey)
	if err != nil {
		t.Fatal(err)
	}
	if got := pairAgentCapability(); got != want {
		t.Fatalf("pair capability = %q, want the daemon's %q", got, want)
	}
	if got := pairAgentCapability(); got != "KeyboardOnly" {
		t.Fatalf("pair capability = %q, want KeyboardOnly", got)
	}
}

func TestOnlyPinPairingModesAdoptTheDaemonCapability(t *testing.T) {
	for _, mode := range []string{"pair", "pair-power", "pair-keys"} {
		if !modePairsWithPin(mode) {
			t.Errorf("%s must use the daemon passkey capability", mode)
		}
	}
	for _, mode := range []string{"arrow", "observe", "keys", "daemon", "inspect", ""} {
		if modePairsWithPin(mode) {
			t.Errorf("%s must keep its legacy capability", mode)
		}
	}
}

func TestPairPasskeyWaitSharesTheDaemonBudget(t *testing.T) {
	now := time.Now()
	if got := passkeyWaitRemaining(now.Add(150*time.Second), now); got != 60*time.Second {
		t.Errorf("150s window wait = %s, want the 60s cap", got)
	}
	if got := passkeyWaitRemaining(now.Add(20*time.Second), now); got != 20*time.Second {
		t.Errorf("20s window wait = %s, want 20s", got)
	}
	if got := passkeyWaitRemaining(now.Add(-time.Second), now); got != 0 {
		t.Errorf("expired window wait = %s, want 0", got)
	}
}

func testPairAgent(peer dbus.ObjectPath, lines chan string) *pairAgent {
	return &pairAgent{
		peer: peer,
		feed: &passkeyFeed{lines: lines},
		wait: func() time.Duration { return time.Second },
	}
}

// Regression: the old agent admitted only the first RequestPasskey (sync.Once)
// and scanned os.Stdin per call, so a retry after a timeout could never be
// answered. The window must allow every attempt BlueZ makes inside it.
func TestPairAgentAcceptsARepeatRequestWithinTheWindow(t *testing.T) {
	peer := dbus.ObjectPath("/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF")
	lines := make(chan string, 2)
	a := testPairAgent(peer, lines)

	lines <- "012345"
	n, err := a.RequestPasskey(peer)
	if err != nil || n != 12345 {
		t.Fatalf("first passkey n=%d err=%v", n, err)
	}
	if !a.submitted() {
		t.Fatal("a submitted passkey must be recorded for the bond cycle")
	}

	lines <- "654321\n"
	n, err = a.RequestPasskey(peer)
	if err != nil || n != 654321 {
		t.Fatalf("second passkey n=%d err=%v (a repeat attempt must be answered)", n, err)
	}
}

func TestPairAgentRejectsExpiredWindowAndForeignPeer(t *testing.T) {
	peer := dbus.ObjectPath("/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF")
	lines := make(chan string, 1)
	a := testPairAgent(peer, lines)
	a.wait = func() time.Duration { return 0 }
	if _, err := a.RequestPasskey(peer); err == nil {
		t.Fatal("expired window must reject")
	}
	a.wait = func() time.Duration { return time.Second }
	if _, err := a.RequestPasskey(dbus.ObjectPath("/org/bluez/hci0/dev_11_22_33_44_55_66")); err == nil {
		t.Fatal("foreign peer must reject")
	}
}

func TestPairBondCycleMatchesTheDaemonOutcome(t *testing.T) {
	now := time.Now()
	until := now.Add(time.Minute)
	if pairBondObserved(true, true, true, until, now) {
		t.Fatal("a bond that existed before the window is not this window's success")
	}
	if pairBondObserved(false, false, true, until, now) {
		t.Fatal("a bond without a submitted passkey is not this window's success")
	}
	if !pairBondObserved(true, false, true, until, now) {
		t.Fatal("passkey submitted + new bond must be reported")
	}
}

// The commissioning order validated in the field: GATT before the agent,
// agent before advertising. A source-level contract keeps a future refactor
// from moving the agent (or its passkey route) ahead of the GATT application.
func TestPairModeKeepsCommissioningOrder(t *testing.T) {
	source, err := os.ReadFile("hci_linux.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(source)
	registration := strings.Index(text, "GattManager1.RegisterApplication")
	agent := strings.Index(text, "AgentManager1.RegisterAgent")
	advertising := strings.Index(text, "advertise(pairContext")
	if registration < 0 || agent < 0 || advertising < 0 {
		t.Fatal("expected GATT registration, agent registration and advertising in hci_linux.go")
	}
	if !(registration < agent && agent < advertising) {
		t.Fatalf("order must be GATT(%d) < agent(%d) < advertising(%d)", registration, agent, advertising)
	}
	if !strings.Contains(text, `RegisterAgent", 0, ap, capability`) {
		t.Fatal("the agent must register the capability selected by pairAgentCapability")
	}
	if strings.Contains(text, `RegisterAgent", 0, ap, "KeyboardDisplay"`) {
		t.Fatal("pair mode must not hardcode KeyboardDisplay")
	}
}

// No per-call scanner and no 29 s literal: the launcher must share the
// daemon's single-reader feed and its wait budget.
func TestPairAgentUsesSharedPasskeyCore(t *testing.T) {
	source, err := os.ReadFile("main_pair_power.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(source)
	start := strings.Index(text, "func (a *pairAgent) RequestPasskey")
	if start < 0 {
		t.Fatal("RequestPasskey not found")
	}
	rest := text[start:]
	end := strings.Index(rest, "\nfunc (a *pairAgent)")
	if end > 0 {
		rest = rest[:end]
	}
	if strings.Contains(rest, "29 * time.Second") {
		t.Error("RequestPasskey still hardcodes the old 29s passkey wait")
	}
	if strings.Contains(rest, "bufio.NewScanner(os.Stdin)") {
		t.Error("RequestPasskey still scans os.Stdin per call")
	}
	if !strings.Contains(rest, "feed.read(") {
		t.Error("RequestPasskey must read from the shared passkey feed")
	}
	for _, file := range []string{"pair_commission.go"} {
		core, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(core), "29 * time.Second") {
			t.Errorf("%s still hardcodes the old 29s passkey wait", file)
		}
	}
}
