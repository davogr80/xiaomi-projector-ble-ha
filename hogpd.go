package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

const daemonVersion = "0.1.0-offline"

// daemonOptions are the non-destructive runtime knobs. Nothing here can
// create, remove or repair a bond.
type daemonOptions struct {
	APIAddr    string
	ExtraGATT  bool
	LayoutFile string
}

type daemon struct {
	c     *dbus.Conn
	peer  dbus.ObjectPath
	root  dbus.ObjectPath
	ch    dbus.ObjectPath
	nodes []gattNode

	report *arrowReport
	obs    *linkObserver

	mu   sync.Mutex
	emit sync.Mutex

	advertising bool
	gattReady   bool
	bonded      bool
	connected   bool
	blocked     string
	layoutFP    string

	armed      bool
	captureGen uint64

	lastKey      string
	lastKeyAt    time.Time
	keysAccepted uint64
	keysRejected uint64

	advMu  sync.Mutex
	mgmtFD int
}

func (d *daemon) Status() daemonStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	snap := d.obs.snapshot()
	st := daemonStatus{
		Version:           daemonVersion,
		Bonded:            d.bonded,
		Connected:         d.connected,
		Subscribed:        d.report.subscribed.Load() && d.armed && d.captureGen != 0,
		Advertising:       d.advertising,
		GATTRegistered:    d.gattReady,
		Generation:        snap.generation,
		MonitorOK:         snap.monitorOK,
		Blocked:           d.blocked,
		LayoutFingerprint: d.layoutFP,
		LastKey:           d.lastKey,
		KeysAccepted:      d.keysAccepted,
		KeysRejected:      d.keysRejected,
		PowerAvailable:    false,
	}
	if !d.lastKeyAt.IsZero() {
		st.LastKeyAt = d.lastKeyAt.UTC().Format(time.RFC3339)
	}
	return st
}

func (d *daemon) freshGate() (gateState, error) {
	bonded, _, peers, err := readPeerFacts(d.c, d.peer)
	if err != nil {
		return gateState{}, err
	}
	snap := d.obs.snapshot()
	d.mu.Lock()
	armed := d.armed
	capture := d.captureGen
	d.mu.Unlock()
	subscribed := d.report.subscribed.Load() && armed
	return gateState{
		Bonded:               bonded,
		Subscribed:           subscribed,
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
	if !d.emit.TryLock() {
		return keyResult{}, notReady(blockBusy)
	}
	defer d.emit.Unlock()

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

// runDaemon is the persistent HOGP mode. It never registers a pairing agent,
// never sets Pairable, never disconnects and never touches bond storage. If the
// existing bond is missing or unreadable it exits without advertising.
func runDaemon(c *dbus.Conn, peer dbus.ObjectPath, address string, opts daemonOptions) {
	if !loopbackOnly(opts.APIAddr) {
		fmt.Fprintln(os.Stderr, "HOGPD_REFUSED: la API solo puede escuchar en loopback (127.0.0.1/::1)")
		os.Exit(2)
	}
	bonded, _, _, err := readPeerFacts(c, peer)
	if err != nil {
		fmt.Fprintln(os.Stderr, "HOGPD_BOND_UNAVAILABLE: no se pudo leer el estado del vínculo en BlueZ:", err)
		os.Exit(3)
	}
	if !bonded {
		fmt.Fprintln(os.Stderr, "HOGPD_BOND_REQUIRED: no hay vínculo Pi-Xiaomi; este modo no empareja ni borra. No se anuncia.")
		os.Exit(3)
	}
	mac, err := net.ParseMAC(address)
	if err != nil {
		fmt.Fprintln(os.Stderr, "HOGPD_BAD_PEER")
		os.Exit(2)
	}
	stopObs, err := observeLink(mac)
	if err != nil {
		fmt.Fprintln(os.Stderr, "HOGPD_HCI_OBSERVER_FAILED:", err)
		os.Exit(4)
	}
	defer stopObs()

	d := &daemon{
		c: c, peer: peer, root: "/hogpd", ch: "/hogpd/hid/report",
		nodes: hidProfileNodes(opts.ExtraGATT), obs: liveLink,
	}
	d.report = &arrowReport{
		onStart: func() {
			d.mu.Lock()
			d.armed = true
			d.captureGen = 0
			d.mu.Unlock()
			fmt.Println("HOGPD_HOGP_SUBSCRIBED")
		},
		onStop: func() {
			d.mu.Lock()
			d.armed = false
			d.captureGen = 0
			d.mu.Unlock()
			fmt.Println("HOGPD_HOGP_UNSUBSCRIBED")
		},
	}
	bluez, err := bluezNameOwner(c)
	if err != nil {
		fmt.Fprintln(os.Stderr, "HOGPD_BLUEZ_UNAVAILABLE:", err)
		os.Exit(4)
	}
	d.report.sender = dbus.Sender(bluez)

	if err := d.registerGATT(); err != nil {
		fmt.Fprintln(os.Stderr, "HOGPD_GATT_REGISTER_FAILED:", err)
		os.Exit(4)
	}
	d.mu.Lock()
	d.gattReady = true
	d.mu.Unlock()
	fmt.Printf("HOGPD_GATT_REGISTERED root=%s nodes=%d extra=%v\n", d.root, len(d.nodes), opts.ExtraGATT)
	d.recordLayout(opts.LayoutFile)

	token := os.Getenv("HOGPD_TOKEN")
	srv := apiServer(opts.APIAddr, newAPIHandler(d, token))
	ln, err := net.Listen("tcp", opts.APIAddr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "HOGPD_API_BIND_FAILED:", err)
		d.unregisterGATT()
		os.Exit(4)
	}
	fmt.Printf("HOGPD_API_READY addr=%s token=%v\n", opts.APIAddr, token != "")

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	go func() { _ = srv.Serve(ln) }()

	d.refresh()
	go d.monitor()

	<-ctx.Done()
	fmt.Println("HOGPD_STOPPING")
	d.setAdvertising(false)
	shutdownCtx, sc := context.WithTimeout(context.Background(), 3*time.Second)
	defer sc()
	_ = srv.Shutdown(shutdownCtx)
	d.unregisterGATT()
	// No Device1.Disconnect: leaving is not a reason to tear down the link.
}

func bluezNameOwner(c *dbus.Conn) (string, error) {
	var owner string
	err := c.BusObject().Call("org.freedesktop.DBus.GetNameOwner", 0, "org.bluez").Store(&owner)
	return owner, err
}

// readPeerFacts reads BlueZ once. It never writes and never removes anything.
func readPeerFacts(c *dbus.Conn, peer dbus.ObjectPath) (bonded, connected bool, peers []string, err error) {
	all, err := bluezObjects(c)
	if err != nil {
		return false, false, nil, err
	}
	d := all[peer]["org.bluez.Device1"]
	if d == nil {
		return false, false, nil, nil
	}
	bonded = d["Bonded"].Value() == true
	connected = d["Connected"].Value() == true
	for path, ifaces := range all {
		if ifaces["org.bluez.Device1"]["Connected"].Value() == true {
			peers = append(peers, string(path))
		}
	}
	return bonded, connected, peers, nil
}

func (d *daemon) registerGATT() error {
	o := objects{}
	add := func(path dbus.ObjectPath, kind string, m map[string]interface{}) props {
		p := props{}
		for k, v := range m {
			p[k] = dbus.MakeVariant(v)
		}
		o[path] = map[string]props{kind: p}
		if err := d.c.Export(p, path, "org.freedesktop.DBus.Properties"); err != nil {
			panic(err)
		}
		return p
	}
	for _, n := range d.nodes {
		path := dbus.ObjectPath(n.Path)
		switch n.UUID {
		case "1812", "180a":
			add(path, "org.bluez.GattService1", map[string]interface{}{"UUID": n.UUID, "Primary": true})
		case "2a4b":
			add(path, "org.bluez.GattCharacteristic1", map[string]interface{}{"UUID": n.UUID, "Service": d.root + "/hid", "Flags": n.Flags})
			d.exportChar(path, val(reportMapValue()))
		case "2a4a":
			add(path, "org.bluez.GattCharacteristic1", map[string]interface{}{"UUID": n.UUID, "Service": d.root + "/hid", "Flags": n.Flags})
			d.exportChar(path, val(hidInfoValue))
		case "2a4d":
			add(path, "org.bluez.GattCharacteristic1", map[string]interface{}{"UUID": n.UUID, "Service": d.root + "/hid", "Flags": n.Flags})
			if err := d.c.Export(d.report, path, "org.bluez.GattCharacteristic1"); err != nil {
				return err
			}
		case "2908":
			add(path, "org.bluez.GattDescriptor1", map[string]interface{}{"UUID": n.UUID, "Characteristic": d.ch, "Flags": n.Flags})
			if err := d.c.Export(val{1, 1}, path, "org.bluez.GattDescriptor1"); err != nil {
				return err
			}
		case "2a50":
			add(path, "org.bluez.GattCharacteristic1", map[string]interface{}{"UUID": n.UUID, "Service": d.root + "/dis", "Flags": n.Flags})
			d.exportChar(path, pnpValue{peer: d.peer, trace: false})
		case "2a4c":
			add(path, "org.bluez.GattCharacteristic1", map[string]interface{}{"UUID": n.UUID, "Service": d.root + "/hid", "Flags": n.Flags})
			d.exportChar(path, &writableChar{})
		case "2a4e":
			add(path, "org.bluez.GattCharacteristic1", map[string]interface{}{"UUID": n.UUID, "Service": d.root + "/hid", "Flags": n.Flags})
			d.exportChar(path, &writableChar{value: []byte{1}})
		default:
			return fmt.Errorf("nodo GATT sin exportador: %s", n.UUID)
		}
	}
	if err := d.c.Export(o, d.root, "org.freedesktop.DBus.ObjectManager"); err != nil {
		return err
	}
	adapter := d.c.Object("org.bluez", "/org/bluez/hci0")
	return adapter.Call("org.bluez.GattManager1.RegisterApplication", 0, d.root, map[string]dbus.Variant{}).Err
}

func (d *daemon) exportChar(path dbus.ObjectPath, v interface{}) {
	if err := d.c.Export(v, path, "org.bluez.GattCharacteristic1"); err != nil {
		panic(err)
	}
}

func (d *daemon) unregisterGATT() {
	if d.c == nil {
		return
	}
	adapter := d.c.Object("org.bluez", "/org/bluez/hci0")
	_ = adapter.Call("org.bluez.GattManager1.UnregisterApplication", 0, d.root).Err
	fmt.Println("HOGPD_GATT_UNREGISTERED")
}

// recordLayout logs the attribute handles BlueZ assigned. It optionally
// compares them with a previous run and reports a permutation instead of
// pretending stability.
func (d *daemon) recordLayout(file string) {
	handles := map[string]uint16{}
	for attempt := 0; attempt < 5; attempt++ {
		all, err := bluezObjects(d.c)
		if err == nil {
			for path, ifaces := range all {
				p := string(path)
				if !strings.HasPrefix(p, string(d.root)+"/") && p != string(d.root) {
					continue
				}
				for _, iface := range []string{"org.bluez.GattService1", "org.bluez.GattCharacteristic1", "org.bluez.GattDescriptor1"} {
					if ifp, ok := ifaces[iface]; ok {
						if h, ok := ifp["Handle"]; ok {
							if n, ok := h.Value().(uint16); ok {
								handles[p] = n
							}
						}
					}
				}
			}
		}
		if len(handles) > 0 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	fp := layoutFingerprint(handles)
	d.mu.Lock()
	d.layoutFP = fp
	d.mu.Unlock()
	fmt.Printf("HOGPD_LAYOUT fingerprint=%s attributes=%d\n", fp, len(handles))
	if file == "" {
		return
	}
	type layoutRecord struct {
		Fingerprint string            `json:"fingerprint"`
		Handles     map[string]uint16 `json:"handles"`
	}
	if prev, err := os.ReadFile(file); err == nil {
		var rec layoutRecord
		if json.Unmarshal(prev, &rec) == nil && rec.Fingerprint != fp {
			fmt.Printf("HOGPD_LAYOUT_CHANGED previous=%s current=%s\n", rec.Fingerprint, fp)
		}
	}
	data, _ := json.MarshalIndent(layoutRecord{Fingerprint: fp, Handles: handles}, "", "  ")
	if err := os.WriteFile(file, data, 0o600); err != nil {
		fmt.Println("HOGPD_LAYOUT_WRITE_FAILED", err)
	}
}

// setAdvertising maintains one connectable instance with Timeout=0. It is
// idempotent; failures close the MGMT socket so the next tick reopens it.
func (d *daemon) setAdvertising(want bool) {
	d.advMu.Lock()
	defer d.advMu.Unlock()
	d.mu.Lock()
	current := d.advertising
	d.mu.Unlock()
	if want == current {
		return
	}
	if want {
		if err := d.addAdvertising(); err != nil {
			fmt.Println("HOGPD_ADVERTISING_FAILED", err)
			d.closeMGMT()
			return
		}
		d.mu.Lock()
		d.advertising = true
		d.mu.Unlock()
		fmt.Println("HOGPD_ADVERTISING_ON instance=1 timeout=0")
		return
	}
	if err := d.removeAdvertising(); err != nil {
		fmt.Println("HOGPD_ADVERTISING_OFF_FAILED", err)
		d.closeMGMT()
	}
	d.mu.Lock()
	d.advertising = false
	d.mu.Unlock()
	fmt.Println("HOGPD_ADVERTISING_OFF")
}

func (d *daemon) mgmt() (int, error) {
	if d.mgmtFD > 0 {
		return d.mgmtFD, nil
	}
	fd, err := managementSocket()
	if err != nil {
		return -1, err
	}
	d.mgmtFD = fd
	// Drop a stale instance left by a previous run; failure is expected when
	// no instance exists.
	_, _ = request(fd, 0x003f, []byte{advInstance})
	return fd, nil
}

func (d *daemon) addAdvertising() error {
	fd, err := d.mgmt()
	if err != nil {
		return err
	}
	params := daemonAdvertisingParams()
	if _, err := request(fd, 0x0054, params); err != nil {
		// Some controllers reject the "Timeout used" flag. The legacy flag
		// set leaves the Timeout field unspecified, whose default is also "no
		// expiration", so behaviour stays non-expiring.
		fmt.Println("HOGPD_ADVERTISING_FLAGS_FALLBACK reason=", err)
		if _, err := request(fd, 0x0054, legacyAdvertisingParams()); err != nil {
			return err
		}
	}
	data := advertisingData(verifiedAdvData(), verifiedScanRsp())
	if data == nil {
		return fmt.Errorf("payload de anuncio inválido")
	}
	if _, err := request(fd, 0x0055, data); err != nil {
		return err
	}
	return nil
}

func (d *daemon) removeAdvertising() error {
	fd, err := d.mgmt()
	if err != nil {
		return err
	}
	_, err = request(fd, 0x003f, []byte{advInstance})
	return err
}

func (d *daemon) closeMGMT() {
	if d.mgmtFD > 0 {
		_ = unix.Close(d.mgmtFD)
		d.mgmtFD = -1
	}
}

// writableChar implements the optional HID Control Point / Protocol Mode
// characteristics. Writes are accepted and ignored; none of them changes the
// report path used by the verified profile.
type writableChar struct {
	value []byte
}

func (w *writableChar) ReadValue(map[string]dbus.Variant) ([]byte, *dbus.Error) {
	return append([]byte{}, w.value...), nil
}

func (w *writableChar) WriteValue(v []byte, _ map[string]dbus.Variant) *dbus.Error {
	fmt.Printf("HOGPD_GATT_WRITE chars=%d\n", len(v))
	return nil
}
