package main

import "time"

// Block reasons are stable, machine-readable strings exposed by GET /state and
// in error bodies. They never imply that a new bond was attempted.
const (
	blockBondMissing      = "bond_missing"
	blockBondUnavailable  = "bond_state_unavailable"
	blockNotSubscribed    = "not_subscribed"
	blockMonitorDown      = "monitor_down"
	blockLinkNotTracked   = "link_not_tracked"
	blockGenerationChange = "generation_changed"
	blockSecondaryLink    = "secondary_connection"
	blockNotConnected     = "peer_not_connected"
	blockBusy             = "busy"
	blockBlueZRestart     = "bluez_restarted"
	blockCommissioning    = "commissioning"
)

// gateState is the coherent set of facts needed to decide whether a report may
// be emitted. The daemon fills it from one BlueZ read plus one HCI snapshot.
type gateState struct {
	Bonded bool
	// Subscribed is BlueZ's StartNotify/StopNotify state (not raw ATT).
	Subscribed bool
	// SubscribedGeneration is the link generation captured when the
	// subscription was observed. Generation 0 is valid for a pre-existing
	// link, so Captured is the sentinel, never the numeric value.
	SubscribedGeneration uint64
	Captured             bool
	// Generation and Tracked come from the HCI observer snapshot.
	Generation uint64
	Tracked    bool
	MonitorOK  bool
	PeerPath   string
	// ConnectedPeers lists every connected Device1 path on the adapter.
	ConnectedPeers []string
}

// gateReason returns "" when a key may be emitted, otherwise the first unmet
// condition. Ordering is deliberate: bond first (never bypassed), then
// subscription, then link identity.
func gateReason(g gateState) string {
	if !g.Bonded {
		return blockBondMissing
	}
	if !g.Subscribed || !g.Captured {
		return blockNotSubscribed
	}
	if !g.MonitorOK {
		return blockMonitorDown
	}
	if !g.Tracked {
		return blockLinkNotTracked
	}
	if g.Generation != g.SubscribedGeneration {
		return blockGenerationChange
	}
	if g.PeerPath == "" {
		return blockNotConnected
	}
	if len(g.ConnectedPeers) != 1 || g.ConnectedPeers[0] != g.PeerPath {
		if len(g.ConnectedPeers) > 1 {
			return blockSecondaryLink
		}
		return blockNotConnected
	}
	return ""
}

// advanceCapture decides when a subscription may be trusted for emission.
// A subscription is trusted only after (a) BlueZ called StartNotify, (b) the
// HCI observer has a link, and (c) the link generation captured at that moment
// has not moved. A generation change drops the trust until a new StartNotify.
func advanceCapture(subscribed, armed, tracked, captured bool, gen, capture uint64) (newArmed, newCaptured bool, newCapture uint64, stale bool) {
	if !subscribed {
		return false, false, 0, false
	}
	if !armed || !tracked {
		return armed, captured, capture, false
	}
	if !captured {
		// Generation 0 is legitimate on a link that existed before the daemon
		// started, so "captured" is a separate flag rather than capture==0.
		return true, true, gen, false
	}
	if gen != capture {
		return false, false, 0, true
	}
	return true, true, capture, false
}

// quietMGMTWithdrawal describes the daemon's Remove Advertising result for the
// current quiet window. Confirmation comes from MGMT, not radio observation.
type quietMGMTWithdrawal string

const (
	quietWithdrawalInactive  quietMGMTWithdrawal = "inactive"
	quietWithdrawalPending   quietMGMTWithdrawal = "pending"
	quietWithdrawalConfirmed quietMGMTWithdrawal = "confirmed"
	quietWithdrawalFailed    quietMGMTWithdrawal = "failed"
)

// daemonStatus is the JSON contract of GET /state. It intentionally omits the
// peer address, link keys and any D-Bus object path detail.
type daemonStatus struct {
	Version           string `json:"version"`
	Bonded            bool   `json:"bonded"`
	Connected         bool   `json:"connected"`
	Subscribed        bool   `json:"subscribed"`
	Advertising       bool   `json:"advertising"`
	GATTRegistered    bool   `json:"gatt_registered"`
	Generation        uint64 `json:"generation"`
	MonitorOK         bool   `json:"monitor_ok"`
	Blocked           string `json:"blocked,omitempty"`
	LayoutFingerprint string `json:"layout_fingerprint,omitempty"`
	Commissioning     bool   `json:"commissioning,omitempty"`
	LastKey           string `json:"last_key,omitempty"`
	LastKeyAt         string `json:"last_key_at,omitempty"`
	KeysAccepted      uint64 `json:"keys_accepted"`
	KeysRejected      uint64 `json:"keys_rejected"`
	// SMPFailures counts received SMP Pairing Failed messages since start.
	SMPFailures uint64 `json:"smp_failures"`
	// PeerRebondSuspected is true when at least two SMP Pairing
	// Request/Failed messages were seen inside the last 60 s and no
	// subscription has completed since: the peer is retrying the bond
	// (§7.9), not sending keys.
	PeerRebondSuspected bool `json:"peer_rebond_suspected"`
	// QuietSeconds is the remaining /quiet window, 0 when not quiet.
	QuietSeconds        int                 `json:"quiet_seconds,omitempty"`
	QuietMGMTWithdrawal quietMGMTWithdrawal `json:"quiet_mgmt_withdrawal"`
	// PowerAvailable is always false in this phase. It exists so callers do
	// not have to guess.
	PowerAvailable bool `json:"power_available"`
}

type keyResult struct {
	Key        string `json:"key"`
	Generation uint64 `json:"generation"`
	PressOK    bool   `json:"press_accepted"`
	ReleaseOK  bool   `json:"release_accepted"`
	HoldMS     int64  `json:"hold_ms"`
}

// daemonControl is what the HTTP layer needs. Implemented by the runtime
// daemon and by fakes in tests.
type daemonControl interface {
	Status() daemonStatus
	SendKey(name string) (keyResult, *apiError)
	// QuietFor arms the advertising silence window and returns the seconds
	// actually left. It never disconnects or touches bonds.
	QuietFor(seconds int) int
	// SubmitPasskey delivers a six-digit passkey to a RequestPasskey call
	// that is currently blocked waiting on the FIFO. It is the only way to
	// answer the agent from outside the container: the FIFO itself has no
	// shell to write into from a stock HA add-on.
	SubmitPasskey(pin string) *apiError
	// StartCommission opens a fresh, time-bounded pairing window in the
	// running process; the control rejects it when a window is already active.
	StartCommission(method string, window time.Duration) *apiError
}

const (
	defaultQuietSeconds = 90
	maxQuietSeconds     = 600
)

// apiError carries the HTTP status and stable reason code.
type apiError struct {
	Status int
	Code   string
	Reason string
}

func (e *apiError) Error() string { return e.Code }

func notReady(reason string) *apiError {
	return &apiError{Status: 409, Code: "not_ready", Reason: reason}
}

func linkChanged(reason string) *apiError {
	return &apiError{Status: 503, Code: "link_changed", Reason: reason}
}
