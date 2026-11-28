package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// smpFrame builds a synthetic HCI-monitor ACL packet carrying one SMP PDU on
// the tracked handle. kind 5 is RX (peer -> host) and kind 4 is TX, matching
// the convention used by the ATT tests. No hardware involved.
func smpFrame(kind byte, handle uint16, op byte) []byte {
	p := []byte{byte(handle), byte(handle>>8) | 0x20, 0, 0, 3, 0, smpCID, 0, op, 0x00, 0x01}
	p[2] = byte(len(p) - 4) // ACL length field
	return append([]byte{kind, 0, 0, 0, byte(len(p)), 0}, p...)
}

func TestSMPCountersFromSyntheticFrames(t *testing.T) {
	d := linkObserver{peer: [6]byte{6, 5, 4, 3, 2, 1}, handle: 0x40, tracked: true}

	if msg := d.accept(smpFrame(5, 0x40, 0x01)); !strings.Contains(msg, "PAIRING_REQUEST") {
		t.Fatalf("pairing request not reported: %q", msg)
	}
	if msg := d.accept(smpFrame(5, 0x40, 0x05)); !strings.Contains(msg, "PAIRING_FAILED") {
		t.Fatalf("pairing failed not reported: %q", msg)
	}
	// A Pairing Response (0x02) is not counted, and nothing is logged.
	if msg := d.accept(smpFrame(5, 0x40, 0x02)); msg != "" {
		t.Fatalf("pairing response must stay silent: %q", msg)
	}
	// TX (host -> peer) is not "received": must not count.
	if msg := d.accept(smpFrame(4, 0x40, 0x01)); msg != "" {
		t.Fatalf("TX SMP must not be logged: %q", msg)
	}
	// Another link's handle must not count.
	if msg := d.accept(smpFrame(5, 0x41, 0x01)); msg != "" {
		t.Fatalf("other handle leaked: %q", msg)
	}
	// A continuation fragment (PB=01) is not a fresh PDU and must not count.
	cont := smpFrame(5, 0x40, 0x01)
	cont[7] = 0x10
	if msg := d.accept(cont); msg != "" {
		t.Fatalf("continuation fragment counted: %q", msg)
	}
	// An untracked observer must not count anything.
	idle := linkObserver{peer: [6]byte{6, 5, 4, 3, 2, 1}, handle: 0x40}
	idle.accept(smpFrame(5, 0x40, 0x05))

	r := d.observability(time.Now())
	if r.smpRequests != 1 || r.smpFailures != 1 {
		t.Fatalf("requests=%d failures=%d, quiero 1/1", r.smpRequests, r.smpFailures)
	}
	if r.recentSMP != 2 {
		t.Fatalf("recentSMP=%d, quiero 2", r.recentSMP)
	}
	if i := idle.observability(time.Now()); i.smpRequests != 0 || i.smpFailures != 0 {
		t.Fatalf("untracked observer counted: %+v", i)
	}
}

func TestPeerRebondSuspectedNeedsTwoRecentEvents(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	d := &linkObserver{}

	if d.observability(now).recentSMP >= 2 {
		t.Fatal("sin eventos no puede sospecharse rebond")
	}
	d.noteSMP(0x01, now.Add(-10*time.Second))
	if d.observability(now).recentSMP != 1 {
		t.Fatal("un evento no basta")
	}
	d.noteSMP(0x05, now.Add(-5*time.Second))
	if got := d.observability(now).recentSMP; got != 2 {
		t.Fatalf("recentSMP=%d, quiero 2", got)
	}

	// A subscription clears the window: the peer got past pairing.
	d.noteSubscribed()
	if got := d.observability(now).recentSMP; got != 0 {
		t.Fatalf("tras suscribirse recentSMP=%d, quiero 0", got)
	}
	if d.observability(now).smpFailures != 1 {
		t.Fatal("los contadores acumulados no se reinician")
	}

	// Events older than the window are pruned, not counted.
	d.noteSMP(0x01, now.Add(-2*rebondWindow))
	if got := d.observability(now).recentSMP; got != 0 {
		t.Fatalf("evento caducado contado: %d", got)
	}
}

func TestAdvertisingBacksOffAfterReconnectStorm(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	d := &linkObserver{}
	// Two short links are not a storm yet.
	for i := 0; i < 2; i++ {
		start := base.Add(time.Duration(i) * time.Second)
		d.noteConnected(start)
		d.noteDisconnected(start.Add(100 * time.Millisecond))
	}
	if d.observability(base.Add(2 * time.Second)).storm {
		t.Fatal("dos enlaces cortos no deben activar el backoff")
	}
	// The third short link does.
	start := base.Add(2 * time.Second)
	d.noteConnected(start)
	d.noteDisconnected(start.Add(100 * time.Millisecond))
	last := start.Add(100 * time.Millisecond)
	rep := d.observability(last.Add(time.Second))
	if !rep.storm {
		t.Fatal("tres enlaces < 2 s deben activar el backoff")
	}
	// Still inside the cooldown.
	if !d.observability(last.Add(stormCooldown - time.Second)).storm {
		t.Fatal("el backoff debe durar hasta el cooldown")
	}
	// Expired.
	if d.observability(last.Add(stormCooldown)).storm {
		t.Fatal("el backoff debe expirar tras el cooldown")
	}

	// A single long link in the window means Android is not in the storm loop.
	long := &linkObserver{}
	for i := 0; i < 3; i++ {
		start := base.Add(time.Duration(i) * time.Second)
		long.noteConnected(start)
		dur := 100 * time.Millisecond
		if i == 1 {
			dur = 5 * time.Second
		}
		long.noteDisconnected(start.Add(dur))
	}
	if long.observability(base.Add(6 * time.Second)).storm {
		t.Fatal("un enlace largo debe descartar el patrón de tormenta")
	}
}

func TestSMPFramesDoNotAffectLinkState(t *testing.T) {
	d := linkObserver{peer: [6]byte{6, 5, 4, 3, 2, 1}, handle: 0x40, tracked: true}
	before := d.snapshot()
	d.accept(smpFrame(5, 0x40, 0x05))
	after := d.snapshot()
	if before != after {
		t.Fatalf("el contador SMP no debe tocar el enlace: %+v -> %+v", before, after)
	}
}

func TestStateExposesSMPObservability(t *testing.T) {
	now := time.Now()
	d := newTestDaemon(t, &linkObserver{})
	d.obs.noteSMP(0x01, now)
	d.obs.noteSMP(0x05, now)

	st := d.Status()
	if st.SMPFailures != 1 {
		t.Fatalf("smp_failures=%d", st.SMPFailures)
	}
	if !st.PeerRebondSuspected {
		t.Fatal("con 2 eventos y sin suscripción debe sospecharse rebond")
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"smp_failures"`, `"peer_rebond_suspected"`} {
		if !strings.Contains(string(raw), field) {
			t.Fatalf("falta %s en %s", field, raw)
		}
	}

	// Once BlueZ reports a subscription the suspicion is cleared, but the
	// cumulative failure counter stays.
	d.report.subscribed.Store(true)
	if d.Status().PeerRebondSuspected {
		t.Fatal("con suscripción activa no debe sospecharse rebond")
	}
}

func TestQuietWindowVetoesAdvertisingOnly(t *testing.T) {
	obs := &linkObserver{}
	d := &daemon{obs: obs, bonded: true, report: &arrowReport{}}
	if !d.wantAdvertising() {
		t.Fatal("sin /quiet debe anunciarse")
	}
	if left := d.QuietFor(90); left < 89 || left > 90 {
		t.Fatalf("quiet_seconds=%d, quiero ~90", left)
	}
	if d.wantAdvertising() {
		t.Fatal("durante /quiet no debe anunciarse")
	}
	// A shorter request never shortens the active window.
	if left := d.QuietFor(5); left < 80 {
		t.Fatalf("una petición corta acortó la ventana: %d", left)
	}
	// An active link is untouched: quiet is only an advertising timer.
	obs.tracked = true
	if d.wantAdvertising() {
		t.Fatal("con enlace activo nunca se anuncia")
	}
	if !obs.snapshot().tracked {
		t.Fatal("quiet no debe tocar el enlace")
	}
	// Expired window restores advertising.
	d.mu.Lock()
	d.quietUntil = time.Now().Add(-time.Second)
	d.mu.Unlock()
	if d.wantAdvertising() {
		t.Fatal("con enlace activo sigue sin anunciarse")
	}
	obs.tracked = false
	if !d.wantAdvertising() {
		t.Fatal("tras caducar /quiet debe volver a anunciarse")
	}
	if got := quietRemaining(time.Now(), time.Time{}); got != 0 {
		t.Fatalf("quietRemaining sin ventana=%d", got)
	}
}
