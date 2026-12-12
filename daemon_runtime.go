package main

import (
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

const daemonVersion = "0.4.15"

// daemonOptions controls the daemon, including its opt-in pairing window.
type daemonOptions struct {
	APIAddr    string
	ExtraGATT  bool
	LayoutFile string
	// Commission opens an explicit, time-bounded pairing window for the one
	// configured peer. It never removes bonds and is off by default.
	Commission    bool
	CommissionBy  time.Duration
	PairingMethod string
	PasskeyFIFO   string
	ADBTarget     string
	// AutoRebond is the one deliberate exception to "it never removes
	// bonds": when the existing bond's reconnection enters a storm (several
	// short-lived links in a row — the observed symptom of Android
	// re-pairing unstably over "Add Remote"), the daemon removes the stale
	// bond itself and opens a fresh ADB commission window, with no human
	// in the loop. Off by default; requires ADBTarget (it needs to read the
	// new PIN automatically).
	AutoRebond bool
}

type daemon struct {
	c     *dbus.Conn
	peer  dbus.ObjectPath
	root  dbus.ObjectPath
	ch    dbus.ObjectPath
	nodes []gattNode

	report *arrowReport
	obs    *linkObserver

	mu     sync.Mutex
	sendMu sync.Mutex

	advertising bool
	bluezStale  bool
	bluezOwner  string
	gattReady   bool
	bonded      bool
	connected   bool
	blocked     string
	layoutFP    string

	armed      bool
	captured   bool
	captureGen uint64

	// Explicit commissioning window. Only the configured peer can use it; the
	// window ends on the first successful pairing or on deadline.
	commissioning bool
	// commissionStarting reserves the right to open a window. It is held across
	// reserveCommissionStart/startCommission so concurrent POSTs cannot both
	// register the same Agent1 path; it is never a substitute for commissioning.
	commissionStarting bool
	commissionUntil    time.Time
	passkeyFIFO        string
	passkeyFIFOPath    string
	adbTarget          string
	pairSeen           bool
	pairableChanged    bool
	// bondedAtStart is the peer's bond state when the window opened. A bond
	// that already existed is NOT evidence that this pairing attempt finished,
	// so commissionCheck only closes on a bond this window actually created.
	bondedAtStart bool
	// passkeyPending is the live wait inside RequestPasskey; Cancel closes it
	// so a cancelled pairing never keeps the agent waiting the full timeout.
	passkeyPending chan struct{}
	// addRemoteNextAt is the earliest time the ADB pairing method may open
	// Xiaomi's "Add remote" screen again. It is set when advertising starts
	// and pushed back by a backoff after each launch, never by a new window.
	addRemoteNextAt time.Time
	// autoRebond and lastAutoRecoveryAt gate the automatic stale-bond
	// recovery (see daemon_autorebond.go): a deliberate, opt-in exception to
	// "never remove bonds", backed off so a projector that is simply off or
	// unreachable cannot drive a tight remove/re-pair loop.
	autoRebond         bool
	lastAutoRecoveryAt time.Time
	// stdinLines carries whole lines read from os.Stdin by the single
	// background reader goroutine started by ensureStdinReader. Buffered to
	// one: RequestPasskey only ever cares about the latest line delivered
	// while it is waiting, and a stale unread line should not block the
	// reader loop from picking up the next one.
	stdinLines   chan string
	stdinStarted bool
	stdinClosed  bool
	stdinMu      sync.Mutex

	lastKey      string
	lastKeyAt    time.Time
	keysAccepted uint64
	keysRejected uint64
	// lastSubscribedAt is the last moment the HID subscription was observed.
	// The silent-loss watchdog only re-pairs inside a short window after it,
	// so a projector that has been off for hours is not re-commissioned.
	lastSubscribedAt time.Time
	subscribedSeen   bool

	// maybeKickUnsubscribed state (daemon_kick.go).
	kickLinkedSince time.Time
	kickLastAt      time.Time
	kickPausedUntil time.Time
	kickCount       int

	// maybeRecoverUnsubscribed state (daemon_unsub_recover.go).
	unsubLinkedSince        time.Time
	resumeEligible, resumed bool
	// silentRecoveryAttemptAt bounds the wait before a silent loss triggers
	// one recovery attempt; it is reset when the subscription returns.
	silentRecoveryAttemptAt time.Time

	// quietUntil is the end of the /quiet window (advertising only). It is
	// purely a timer: it never disconnects, unsubscribes or touches bonds.
	quietUntil      time.Time
	quietGeneration uint64
	quietWithdrawal quietMGMTWithdrawal

	advMu  sync.Mutex
	mgmtFD int

	// Injection points for offline tests. Nil means the real BlueZ/HCI/API
	// implementation. They never widen what the daemon is allowed to do.
	facts               func() (bonded, connected bool, peers []string, err error)
	emitReport          func([]byte) error
	advWant             func(bool)
	owner               func() (string, error)
	withdrawAdvertising func() error

	// addAdvertisingAttempt lets tests exercise the ENOMEM-retry logic in
	// addAdvertising without a live MGMT socket. nil in production.
	addAdvertisingAttempt func() error
}

// peerFacts reads the peer view from BlueZ, or from the injected source in
// tests. It is read-only either way.
func (d *daemon) peerFacts() (bonded, connected bool, peers []string, err error) {
	if d.facts != nil {
		return d.facts()
	}
	return readPeerFacts(d.c, d.peer)
}

func (d *daemon) Status() daemonStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	snap := d.obs.snapshot()
	now := time.Now()
	obs := d.obs.observability(now)
	quietSeconds := quietRemaining(now, d.quietUntil)
	withdrawal := quietWithdrawalInactive
	if quietSeconds > 0 {
		withdrawal = d.quietWithdrawal
	}
	st := daemonStatus{
		Version:             daemonVersion,
		Bonded:              d.bonded,
		Connected:           d.connected,
		Subscribed:          d.report.subscribed.Load() && d.armed && d.captured,
		Advertising:         d.advertising,
		GATTRegistered:      d.gattReady,
		Generation:          snap.generation,
		MonitorOK:           snap.monitorOK,
		Blocked:             d.blocked,
		LayoutFingerprint:   d.layoutFP,
		Commissioning:       d.commissioning,
		LastKey:             d.lastKey,
		KeysAccepted:        d.keysAccepted,
		KeysRejected:        d.keysRejected,
		SMPFailures:         obs.smpFailures,
		PeerRebondSuspected: !d.report.subscribed.Load() && obs.recentSMP >= 2,
		QuietSeconds:        quietSeconds,
		QuietMGMTWithdrawal: withdrawal,
		PowerAvailable:      false,
	}
	if !d.lastKeyAt.IsZero() {
		st.LastKeyAt = d.lastKeyAt.UTC().Format(time.RFC3339)
	}
	return st
}

// QuietFor arms the advertising silence window. It is additive (a shorter
// request never shortens a longer one), bounded by the caller, and it only
// affects advertising: no link, subscription or bond is touched.
func (d *daemon) QuietFor(seconds int) int {
	if seconds < 1 {
		seconds = defaultQuietSeconds
	}
	if seconds > maxQuietSeconds {
		seconds = maxQuietSeconds
	}
	d.mu.Lock()
	now := time.Now()
	if !d.quietActive(now) {
		d.quietGeneration++
		d.quietWithdrawal = quietWithdrawalPending
	}
	until := now.Add(time.Duration(seconds) * time.Second)
	if until.After(d.quietUntil) {
		d.quietUntil = until
	}
	left := quietRemaining(now, d.quietUntil)
	d.mu.Unlock()
	return left
}

// quietActive reports whether advertising must stay off. Caller holds d.mu.
func (d *daemon) quietActive(now time.Time) bool {
	return now.Before(d.quietUntil)
}

// quietRemaining rounds up so a 90 s window never reports 89 s immediately.
func quietRemaining(now, until time.Time) int {
	if !now.Before(until) {
		return 0
	}
	return int((until.Sub(now) + time.Second - 1) / time.Second)
}

func (d *daemon) freshGate() (gateState, error) {
	bonded, _, peers, err := d.peerFacts()
	if err != nil {
		return gateState{}, err
	}
	snap := d.obs.snapshot()
	d.mu.Lock()
	armed := d.armed && (!d.resumed || snap.encrypted)
	captured := d.captured
	capture := d.captureGen
	d.mu.Unlock()
	subscribed := d.report.subscribed.Load() && armed
	return gateState{
		Bonded:               bonded,
		Subscribed:           subscribed,
		Captured:             captured,
		SubscribedGeneration: capture,
		Generation:           snap.generation,
		Tracked:              snap.tracked,
		MonitorOK:            snap.monitorOK,
		PeerPath:             string(d.peer),
		ConnectedPeers:       peers,
	}, nil
}

func (d *daemon) SendKey(name string) (keyResult, *apiError) {
	spec, ok := lookupKey(name)
	if !ok {
		return keyResult{}, &apiError{Status: 400, Code: "unknown_key"}
	}
	if !d.sendMu.TryLock() {
		return keyResult{}, notReady(blockBusy)
	}
	defer d.sendMu.Unlock()

	d.mu.Lock()
	stale := d.bluezStale
	d.mu.Unlock()
	if stale {
		return keyResult{}, linkChanged(blockBlueZRestart)
	}

	g, err := d.freshGate()
	if err != nil {
		return keyResult{}, linkChanged(blockBondUnavailable)
	}
	reason := gateReason(g)
	if reason != "" {
		d.reject()
		switch reason {
		case blockBondMissing:
			return keyResult{}, notReady(reason)
		case blockNotSubscribed:
			return keyResult{}, notReady(reason)
		default:
			return keyResult{}, linkChanged(reason)
		}
	}

	emit := func(v []byte) error {
		if d.emitReport != nil {
			return d.emitReport(v)
		}
		return d.c.Emit(d.ch, "org.freedesktop.DBus.Properties.PropertiesChanged",
			"org.bluez.GattCharacteristic1", map[string]dbus.Variant{"Value": dbus.MakeVariant(v)}, []string{})
	}
	press := emit([]byte{0, 0, spec.Usage, 0, 0, 0, 0, 0})
	time.Sleep(spec.Hold)
	release := emit(make([]byte, 8))
	res := keyResult{
		Key:        spec.Name,
		Generation: g.Generation,
		PressOK:    press == nil,
		ReleaseOK:  release == nil,
		HoldMS:     spec.Hold.Milliseconds(),
	}
	if press != nil {
		d.reject()
		return keyResult{}, &apiError{Status: 503, Code: "emit_failed", Reason: "press_report_rejected"}
	}
	d.mu.Lock()
	d.lastKey = spec.Name
	d.lastKeyAt = time.Now()
	d.keysAccepted++
	d.mu.Unlock()
	if release != nil {
		// The press may already have reached the host; report it, do not retry.
		return res, &apiError{Status: 502, Code: "release_failed", Reason: "press_may_have_been_delivered"}
	}
	return res, nil
}

func (d *daemon) reject() {
	d.mu.Lock()
	d.keysRejected++
	d.mu.Unlock()
}

// currentOwner returns the D-Bus owner of org.bluez, or the injected value in
// tests. A restart of bluetoothd invalidates the pairing sender and every GATT
// registration made through the old process.
func (d *daemon) currentOwner() (string, error) {
	if d.owner != nil {
		return d.owner()
	}
	return bluezNameOwner(d.c)
}
