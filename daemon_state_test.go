package main

import "testing"

const testPeer = "/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF"

func readyGate() gateState {
	return gateState{
		Bonded:               true,
		Subscribed:           true,
		SubscribedGeneration: 7,
		Generation:           7,
		Tracked:              true,
		MonitorOK:            true,
		PeerPath:             testPeer,
		ConnectedPeers:       []string{testPeer},
	}
}

func TestGateReady(t *testing.T) {
	if r := gateReason(readyGate()); r != "" {
		t.Fatalf("reason=%q", r)
	}
}

func TestGateFailsClosed(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*gateState)
		want   string
	}{
		{"sin vínculo", func(g *gateState) { g.Bonded = false }, blockBondMissing},
		{"sin vínculo y sin suscripción", func(g *gateState) { g.Bonded = false; g.Subscribed = false }, blockBondMissing},
		{"sin suscripción", func(g *gateState) { g.Subscribed = false }, blockNotSubscribed},
		{"monitor caído", func(g *gateState) { g.MonitorOK = false }, blockMonitorDown},
		{"sin enlace", func(g *gateState) { g.Tracked = false }, blockLinkNotTracked},
		{"generación distinta", func(g *gateState) { g.Generation = 8 }, blockGenerationChange},
		{"generación sin capturar", func(g *gateState) { g.SubscribedGeneration = 0 }, blockGenerationChange},
		{"sin peer", func(g *gateState) { g.PeerPath = "" }, blockNotConnected},
		{"segunda conexión", func(g *gateState) {
			g.ConnectedPeers = append(g.ConnectedPeers, "/org/bluez/hci0/dev_11_22_33_44_55_66")
		}, blockSecondaryLink},
		{"otro peer conectado", func(g *gateState) { g.ConnectedPeers = []string{"/org/bluez/hci0/dev_11_22_33_44_55_66"} }, blockNotConnected},
		{"sin conexiones", func(g *gateState) { g.ConnectedPeers = nil }, blockNotConnected},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := readyGate()
			tc.mutate(&g)
			if got := gateReason(g); got != tc.want {
				t.Fatalf("reason=%q, quiero %q", got, tc.want)
			}
		})
	}
}

func TestAdvanceCaptureRequiresFreshSubscription(t *testing.T) {
	// StartNotify before the HCI observer sees the link: wait.
	if armed, cap, stale := advanceCapture(true, true, false, 4, 0); !armed || cap != 0 || stale {
		t.Fatalf("sin enlace: armed=%v cap=%d stale=%v", armed, cap, stale)
	}
	// Link seen: capture its generation.
	armed, cap, stale := advanceCapture(true, true, true, 4, 0)
	if !armed || cap != 4 || stale {
		t.Fatalf("captura: armed=%v cap=%d stale=%v", armed, cap, stale)
	}
	// Same generation: stable.
	if _, c, _ := advanceCapture(true, true, true, 4, 4); c != 4 {
		t.Fatalf("cap=%d", c)
	}
	// Reconnect (generation changed): drop trust and demand StartNotify again.
	armed, cap, stale = advanceCapture(true, true, true, 5, 4)
	if armed || cap != 0 || !stale {
		t.Fatalf("reconexión: armed=%v cap=%d stale=%v", armed, cap, stale)
	}
	// Still subscribed but not re-armed: must not recapture on its own.
	if armed, cap, _ := advanceCapture(true, false, true, 5, 0); armed || cap != 0 {
		t.Fatalf("rearmado espontáneo: armed=%v cap=%d", armed, cap)
	}
	// StopNotify clears everything.
	if armed, cap, _ := advanceCapture(false, true, true, 5, 5); armed || cap != 0 {
		t.Fatalf("stop: armed=%v cap=%d", armed, cap)
	}
}

func TestPowerIsNotAnAPIAcceptableKey(t *testing.T) {
	if _, ok := lookupKey("power"); ok {
		t.Fatal("power no debe estar en la lista de teclas")
	}
	if !powerRequested("power") {
		t.Fatal("powerRequested no reconoce power")
	}
	for _, name := range []string{"right", "left", "down", "up", "select", "volume_up", "volume_down", "menu"} {
		if _, ok := lookupKey(name); !ok {
			t.Errorf("falta la tecla verificada %q", name)
		}
	}
	if _, ok := lookupKey("back"); ok {
		t.Fatal("back (0x29) no está verificado y no debe aceptarse")
	}
	if _, ok := lookupKey("RIGHT"); ok {
		t.Fatal("los nombres son sensibles a mayúsculas")
	}
}

func TestMenuKeepsLongPress(t *testing.T) {
	k, ok := lookupKey("menu")
	if !ok {
		t.Fatal("menu ausente")
	}
	if k.Usage != 0x65 || k.Hold != menuKeyHold {
		t.Fatalf("menu=%+v", k)
	}
}

func TestLoopbackOnly(t *testing.T) {
	valid := []string{"127.0.0.1:8765", "127.0.0.2:1", "[::1]:8765", "localhost:8765"}
	for _, a := range valid {
		if !loopbackOnly(a) {
			t.Errorf("%s debería ser loopback", a)
		}
	}
	invalid := []string{"0.0.0.0:8765", ":8765", "192.0.2.10:8765", "example.com:80", "127.0.0.1"}
	for _, a := range invalid {
		if loopbackOnly(a) {
			t.Errorf("%s no debería aceptarse", a)
		}
	}
}
