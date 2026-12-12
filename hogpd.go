package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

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
		if !opts.Commission {
			fmt.Fprintln(os.Stderr, "HOGPD_BOND_REQUIRED: no hay vínculo Pi-Xiaomi; este modo no empareja ni borra. No se anuncia.")
			os.Exit(3)
		}
		fmt.Println("HOGPD_COMMISSIONING_NO_BOND (ventana explícita; sin borrar vínculos)")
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
		nodes: withBattery(hidProfileNodes(opts.ExtraGATT)), obs: liveLink, adbTarget: opts.ADBTarget,
		passkeyFIFOPath: opts.PasskeyFIFO, autoRebond: opts.AutoRebond,
	}
	d.report = &arrowReport{
		onStart: func() {
			d.mu.Lock()
			d.resumeEligible, d.resumed = false, false
			d.armed = true
			d.captured = false
			d.captureGen = 0
			d.mu.Unlock()
			// A completed subscription ends the rebond-suspicion window: the
			// peer got past pairing, so older SMP retries are stale evidence.
			d.obs.noteSubscribed()
			fmt.Println("HOGPD_HOGP_SUBSCRIBED")
		},
		onStop: func() {
			d.mu.Lock()
			d.resumeEligible, d.resumed = false, false
			d.armed = false
			d.captured = false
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
	d.bluezOwner = bluez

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

	if opts.Commission {
		if err := d.startCommission(time.Now().Add(opts.CommissionBy), opts.PasskeyFIFO, opts.PairingMethod); err != nil {
			fmt.Fprintln(os.Stderr, "HOGPD_COMMISSION_START_FAILED:", err)
			d.unregisterGATT()
			_ = srv.Close()
			os.Exit(5)
		}
		defer d.finishCommission("shutdown")
	}

	d.refresh()
	go d.monitor()
	go d.advertisingLoop()

	<-ctx.Done()
	fmt.Println("HOGPD_STOPPING")
	d.setAdvertising(false)
	shutdownCtx, sc := context.WithTimeout(context.Background(), 3*time.Second)
	defer sc()
	_ = srv.Shutdown(shutdownCtx)
	d.unregisterGATT()
	// No Device1.Disconnect: leaving is not a reason to tear down the link.
}

// advertisingLoop applies wantAdvertising once a second. It is independent of
// the state tick so a dead HCI monitor still causes the instance to be removed
// instead of remaining advertised as if the daemon were operational.
func (d *daemon) advertisingLoop() {
	tick := time.NewTicker(1 * time.Second)
	defer tick.Stop()
	for range tick.C {
		d.setAdvertising(d.wantAdvertising())
	}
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
		case "1812", "180a", "180f":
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
		case "2a19":
			add(path, "org.bluez.GattCharacteristic1", map[string]interface{}{"UUID": n.UUID, "Service": d.root + "/bas", "Flags": n.Flags})
			d.exportChar(path, val{100})
		case "2a50":
			add(path, "org.bluez.GattCharacteristic1", map[string]interface{}{"UUID": n.UUID, "Service": d.root + "/dis", "Flags": n.Flags})
			d.exportChar(path, pnpValue{peer: d.peer, trace: true})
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
	if want == d.advertising {
		d.mu.Unlock()
		return
	}
	quiet := d.quietActive(time.Now())
	generation := d.quietGeneration
	if want && quiet {
		d.mu.Unlock()
		return // /quiet may have started after wantAdvertising returned.
	}
	d.mu.Unlock()
	if want {
		if err := d.addAdvertising(); err != nil {
			fmt.Println("HOGPD_ADVERTISING_FAILED", err)
			d.closeMGMT()
			return
		}
		d.mu.Lock()
		d.advertising = true
		// Start the "no passive reconnect" timer when advertising really
		// begins, not at daemon startup. A link arriving before the delay
		// leaves the projector screen untouched.
		d.addRemoteNextAt = time.Now().Add(addRemoteDelay)
		d.mu.Unlock()
		fmt.Println("HOGPD_ADVERTISING_ON instance=1 timeout=0")
		return
	}
	err := d.removeAdvertising()
	d.mu.Lock()
	d.advertising = false
	if quiet && generation == d.quietGeneration && d.quietActive(time.Now()) {
		d.quietWithdrawal = quietWithdrawalConfirmed
		if err != nil {
			d.quietWithdrawal = quietWithdrawalFailed
		}
	}
	d.mu.Unlock()
	if err != nil {
		fmt.Println("HOGPD_ADVERTISING_OFF_FAILED", err)
		d.closeMGMT()
		return
	}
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

// addAdvertisingParams issues MGMT Add Advertising (0x0054), falling back to
// the legacy flag set on the first failure. It is the half of addAdvertising
// that can return "cannot allocate memory" (MGMT_STATUS_NO_RESOURCES) when
// the controller's advertising-instance table still holds an entry from a
// previous cycle that Remove Advertising has not fully drained yet — the
// failure observed in the field during 2026-12-12's reconnect churn (see
// docs/field-notes.md §10.1). Field evidence showed this is transient: a
// Remove Advertising on the same instance followed by one retry clears it
// without ever touching the bond, so callers get one retry before giving up.
func (d *daemon) addAdvertisingParams(fd int) error {
	if d.addAdvertisingAttempt != nil {
		return d.addAdvertisingAttempt()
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
	return nil
}

func (d *daemon) addAdvertising() error {
	fd, err := d.mgmt()
	if err != nil {
		return err
	}
	if err := d.addAdvertisingParams(fd); err != nil {
		// Defensively drop whatever instance the controller thinks it still
		// holds and retry once. Remove Advertising on an instance that was
		// never added is expected to fail harmlessly (same assumption mgmt()
		// already makes on open), so this is safe even when the first
		// failure had nothing to do with a stuck instance.
		fmt.Println("HOGPD_ADVERTISING_RETRY reason=", err)
		_, _ = request(fd, 0x003f, []byte{advInstance})
		if err := d.addAdvertisingParams(fd); err != nil {
			return err
		}
	}
	ad, rsp := verifiedAdvData(), verifiedScanRsp()
	d.mu.Lock()
	if d.bonded && !d.commissioning {
		ad, rsp = reconnectAdvertisement()
	}
	d.mu.Unlock()
	data := advertisingData(ad, rsp)
	if data == nil {
		return fmt.Errorf("payload de anuncio inválido")
	}
	if _, err := request(fd, 0x0055, data); err != nil {
		return err
	}
	return nil
}

func (d *daemon) removeAdvertising() error {
	if d.withdrawAdvertising != nil {
		return d.withdrawAdvertising()
	}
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
