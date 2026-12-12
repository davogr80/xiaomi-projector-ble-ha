//go:build linux

package main

// Linux-only entry point and HCI/MGMT plumbing. Everything that touches
// AF_BLUETOOTH, SockaddrHCI or SYS_IOCTL lives here so the rest of the package
// (daemon lifecycle, gate, API, parsers) builds and is race-tested on
// darwin/macOS. See hci_stub.go for the non-Linux signatures.

import (
	"context"
	"encoding/binary"
	"flag"
	"fmt"
	"net"
	"os"
	"strings"
	"time"
	"unsafe"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

func main() {
	mode := flag.String("mode", "pair", "pair, arrow, observe o pair-power, keys, pair-keys, daemon, inspect")
	checkConfig := flag.Bool("check-config", false, "validar parámetros sin tocar BlueZ")
	checkHost := flag.Bool("check-host", false, "sondear acceso HCI MGMT en el host sin enviar comandos")
	haAddon := flag.Bool("ha-addon", false, "validar acceso HCI MGMT desde el add-on de HAOS")
	checkBlueZ := flag.Bool("check-bluez", false, "consultar solo el estado del Xiaomi en BlueZ")
	apiAddr := flag.String("api", "127.0.0.1:8765", "dirección loopback de la API del modo daemon")
	hogpExtra := flag.Bool("hogp-extra", false, "añadir HID Control Point (2A4C) y Protocol Mode (2A4E), no probados en físico")
	layoutFile := flag.String("layout-file", "", "registrar y comparar la huella de handles GATT entre arranques")
	commission := flag.Bool("commission", false, "ventana explícita de alta para el peer configurado; no borra vínculos")
	commissionBy := flag.Duration("commission-window", 5*time.Minute, "duración máxima de la ventana de alta")
	pairingMethod := flag.String("pairing-method", pairingPasskey, "método de alta con --commission: passkey, justworks o adb")
	passkeyFIFO := flag.String("passkey-fifo", "/run/hogpd-passkey.fifo", "FIFO 0600 para introducir el passkey sin argv ni logs")
	adbTarget := flag.String("adb-target", "", "destino ADB IPv4 privado host:puerto para pairing-method=adb")
	haADBEntity := flag.String("ha-adb-entity", "", "entidad media_player de androidtv: los comandos ADB pasan por HA (adbd solo admite una sesión TCP)")
	autoRebond := flag.Bool("auto-rebond", false, "si una reconexion con el bond existente entra en storm (varios enlaces cortos seguidos), borrar el vinculo y reabrir una ventana de alta ADB en automatico, sin intervencion humana; requiere --adb-target")
	advNoCoD := flag.Bool("adv-no-cod", false, "omitir Class of Device del anuncio de emparejamiento")
	flag.Parse()
	pairContext := context.Background()
	if *mode == "pair" && !*checkHost && !*checkConfig && !*checkBlueZ {
		ctx, stop := pairSignalContext()
		defer stop()
		defer func() {
			if ctx.Err() != nil {
				os.Exit(1)
			}
		}()
		pairContext = ctx
	}
	// Deja que el adaptador termine transiciones previas (p. ej. parada de
	// publicidad de un ensayo anterior) antes de tocar el controlador.
	waitPairWindow(pairContext, 2*time.Second)
	if pairContext.Err() != nil {
		return
	}
	valid := map[string]bool{"pair": true, "arrow": true, "observe": true, "pair-power": true, "keys": true, "pair-keys": true, "daemon": true, "inspect": true}
	if flag.NArg() != 0 || !valid[*mode] {
		fmt.Fprintln(os.Stderr, "modo inválido: usa pair, arrow, observe, pair-power, keys, pair-keys, daemon o inspect")
		os.Exit(2)
	}
	if *haAddon && (*mode != "daemon" || *checkBlueZ || *checkConfig) {
		fmt.Fprintln(os.Stderr, "--ha-addon requiere --mode daemon (opcionalmente con --check-host)")
		os.Exit(2)
	}
	if *commission && *mode == "daemon" {
		if err := validatePairingSettings(*pairingMethod, *adbTarget); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	if err := configureHAADB(*haADBEntity); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if *autoRebond && *adbTarget == "" {
		fmt.Fprintln(os.Stderr, "--auto-rebond requiere --adb-target (necesita leer el PIN sin intervención humana)")
		os.Exit(2)
	}
	if (*checkHost || *haAddon) && !*checkConfig && *mode != "inspect" {
		if !*haAddon {
			if err := requireHost(); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(2)
			}
		}
		err := probeManagementSocket()
		if err != nil {
			fmt.Fprintln(os.Stderr, "HCI MGMT:", err)
			os.Exit(2)
		}
		if *checkHost {
			fmt.Println("HOST_MGMT_OK")
			return
		}
	}
	address := os.Getenv("XIAOMI_BLE_PEER")
	peer, err := peerPath(address)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if *checkConfig {
		fmt.Println("PAIR_CONFIG_OK")
		return
	}
	if *mode == "inspect" {
		runInspect(peer)
		return
	}
	if !*checkBlueZ && !*haAddon {
		if err := requireHost(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	c, e := dbus.SystemBus()
	if e != nil {
		panic(e)
	}
	defer c.Close()
	if *checkBlueZ {
		all, err := bluezObjects(c)
		if err != nil {
			panic(err)
		}
		d := all[peer]["org.bluez.Device1"]
		if d == nil {
			fmt.Println("BLUEZ_PEER_UNKNOWN")
			return
		}
		fmt.Printf("BLUEZ_READ_OK Paired=%v Bonded=%v Connected=%v\n", d["Paired"].Value(), d["Bonded"].Value(), d["Connected"].Value())
		return
	}
	if *mode == "daemon" {
		runDaemon(c, peer, address, daemonOptions{
			APIAddr: *apiAddr, ExtraGATT: *hogpExtra, LayoutFile: *layoutFile,
			Commission: *commission, CommissionBy: *commissionBy, PasskeyFIFO: *passkeyFIFO, PairingMethod: *pairingMethod, ADBTarget: *adbTarget,
			AutoRebond: *autoRebond,
		})
		return
	}
	if modeObservesHCI(*mode) {
		mac, _ := net.ParseMAC(address)
		stop, err := observeLink(mac, *mode == "pair")
		if err != nil {
			panic(err)
		}
		defer stop()
	}
	o := objects{}
	root := dbus.ObjectPath("/hogp")
	svc := root + "/hid"
	ch := svc + "/report"
	// The window starts before GATT/agent registration so every wait below
	// shares one deadline. The daemon's commissioning core uses the same
	// budget for RequestPasskey and the bond cycle.
	duration := modeDuration(*mode)
	pairStarted := time.Now()
	pairUntil := pairStarted.Add(duration)
	add := func(path dbus.ObjectPath, kind string, m map[string]interface{}) props {
		p := props{}
		for k, v := range m {
			p[k] = dbus.MakeVariant(v)
		}
		o[path] = map[string]props{kind: p}
		c.Export(p, path, "org.freedesktop.DBus.Properties")
		return p
	}
	add(svc, "org.bluez.GattService1", map[string]interface{}{"UUID": "1812", "Primary": true})
	char := func(path dbus.ObjectPath, uuid string, v val, flags ...string) {
		add(path, "org.bluez.GattCharacteristic1", map[string]interface{}{"UUID": uuid, "Service": svc, "Flags": flags})
		c.Export(v, path, "org.bluez.GattCharacteristic1")
	}
	char(svc+"/map", "2a4b", val{5, 1, 9, 6, 161, 1, 133, 1, 5, 7, 25, 224, 41, 231, 21, 0, 37, 1, 117, 1, 149, 8, 129, 2, 149, 1, 117, 8, 129, 1, 149, 5, 117, 1, 5, 8, 25, 1, 41, 5, 145, 2, 149, 1, 117, 3, 145, 1, 149, 6, 117, 8, 21, 40, 37, 254, 5, 7, 25, 40, 41, 254, 129, 0, 5, 12, 9, 1, 161, 1, 133, 241, 21, 0, 37, 1, 117, 1, 149, 24, 9, 181, 9, 182, 9, 183, 9, 205, 9, 226, 9, 229, 9, 231, 9, 233, 9, 234, 10, 82, 1, 10, 83, 1, 10, 84, 1, 10, 85, 1, 10, 131, 1, 10, 138, 1, 10, 146, 1, 10, 148, 1, 10, 33, 2, 10, 35, 2, 10, 36, 2, 10, 37, 2, 10, 38, 2, 10, 39, 2, 10, 42, 2, 129, 2, 192, 192}, "read")
	char(svc+"/info", "2a4a", val{0x11, 1, 0, 2}, "read")
	var bluez string
	if err := c.BusObject().Call("org.freedesktop.DBus.GetNameOwner", 0, "org.bluez").Store(&bluez); err != nil {
		panic(err)
	}
	report := &arrowReport{sender: dbus.Sender(bluez)}
	add(ch, "org.bluez.GattCharacteristic1", map[string]interface{}{"UUID": "2a4d", "Service": svc, "Flags": []string{"read", "notify"}})
	if err := c.Export(report, ch, "org.bluez.GattCharacteristic1"); err != nil {
		panic(err)
	}
	desc := ch + "/ref"
	add(desc, "org.bluez.GattDescriptor1", map[string]interface{}{"UUID": "2908", "Characteristic": ch, "Flags": []string{"read"}})
	c.Export(val{1, 1}, desc, "org.bluez.GattDescriptor1")
	dis := root + "/dis"
	pnp := dis + "/pnp"
	add(dis, "org.bluez.GattService1", map[string]interface{}{"UUID": "180a", "Primary": true})
	add(pnp, "org.bluez.GattCharacteristic1", map[string]interface{}{"UUID": "2a50", "Service": dis, "Flags": []string{"read"}})
	if err := c.Export(pnpValue{peer: peer, trace: *mode == "observe" || *mode == "pair-power" || *mode == "keys" || *mode == "pair-keys"}, pnp, "org.bluez.GattCharacteristic1"); err != nil {
		panic(err)
	}
	c.Export(o, root, "org.freedesktop.DBus.ObjectManager")
	b := c.Object("org.bluez", "/org/bluez/hci0")
	if e = b.Call("org.bluez.GattManager1.RegisterApplication", 0, root, map[string]dbus.Variant{}).Err; e != nil {
		panic(e)
	}
	defer b.Call("org.bluez.GattManager1.UnregisterApplication", 0, root)
	var pairing *pairAgent
	if *mode != "keys" {
		ap := dbus.ObjectPath("/pairing_trial_agent")
		pairing = newPairAgent(peer, pairUntil)
		if e = c.Export(pairing, ap, "org.bluez.Agent1"); e != nil {
			panic(e)
		}
		am := c.Object("org.bluez", "/org/bluez")
		// Every launcher window that asks for a PIN registers the same
		// capability as the daemon's --commission (KeyboardOnly), so BlueZ
		// asks for the code instead of choosing a display/confirmation path.
		// Observation-only modes keep their legacy capability.
		capability := "KeyboardDisplay"
		if modePairsWithPin(*mode) {
			capability = pairAgentCapability()
		}
		if e = am.Call("org.bluez.AgentManager1.RegisterAgent", 0, ap, capability).Err; e != nil {
			panic(e)
		}
		defer am.Call("org.bluez.AgentManager1.UnregisterAgent", 0, ap)
		if e = am.Call("org.bluez.AgentManager1.RequestDefaultAgent", 0, ap).Err; e != nil {
			panic(e)
		}
		fmt.Println("AGENT_READY " + capability)
	}
	runMode := func() {
		switch *mode {
		case "pair-power":
			runPowerProbe(c, ch, peer, report, liveLink, duration, 130*time.Second)
		case "keys":
			runKeysWindow(c, ch, report, liveLink, duration, 160*time.Second)
		case "pair-keys":
			runKeysWindow(c, ch, report, liveLink, duration, 45*time.Second)
		case "pair":
			// Same cycle decision as the daemon: a bond counts only when this
			// window submitted a passkey and the peer was not bonded before.
			// The window still runs to its deadline so the GATT application
			// stays up for PnP and the HOGP subscription.
			seen := func() bool { return pairing != nil && pairing.submitted() }
			pairWindowWithBond(pairContext, pairUntil, func() (bool, error) {
				bonded, _, _, err := readPeerFacts(c, peer)
				return bonded, err
			}, seen)
			// Cierre explícito: un recuento final o `unknown`, nunca silencio
			// que el lanzador pudiera interpretar como cero.
			if liveLink == nil {
				fmt.Println(pairFinalLine(time.Since(pairStarted), 0, false))
			} else {
				attempts, known := liveLink.connectionAttemptsState()
				fmt.Println(pairFinalLine(time.Since(pairStarted), attempts, known))
			}
		case "arrow":
			runArrowWindow(c, ch, peer, report, duration)
		default:
			time.Sleep(duration)
		}
	}
	if liveLink != nil && liveLink.snapshot().tracked && *mode != "pair" && *mode != "pair-power" && *mode != "keys" && *mode != "pair-keys" {
		fmt.Println("ALREADY_CONNECTED_NO_ADVERTISING")
		runMode()
		return
	}
	if *mode == "pair" && liveLink != nil {
		go func() {
			for i := 0; i < 6; i++ {
				time.Sleep(15 * time.Second)
				attempts, known := liveLink.connectionAttemptsState()
				fmt.Println(pairHeartbeatLineState(time.Since(pairStarted), attempts, known))
			}
		}()
	}
	if e = advertise(pairContext, duration, *advNoCoD, runMode); e != nil && pairContext.Err() == nil {
		panic(e)
	}
}

var le = binary.LittleEndian

const index uint16 = 0
const instance byte = 1

func request(fd int, op uint16, body []byte) ([]byte, error) {
	h := make([]byte, 6)
	le.PutUint16(h, op)
	le.PutUint16(h[2:], index)
	le.PutUint16(h[4:], uint16(len(body)))
	if _, e := unix.Write(fd, append(h, body...)); e != nil {
		return nil, e
	}
	until := time.Now().Add(5 * time.Second)
	b := make([]byte, 1024)
	for time.Now().Before(until) {
		n, e := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, 400)
		if e != nil {
			return nil, e
		}
		if n == 0 {
			continue
		}
		n, e = unix.Read(fd, b)
		if e != nil {
			return nil, e
		}
		if n < 9 || le.Uint16(b[2:]) != index || le.Uint16(b[6:]) != op {
			continue
		}
		event := le.Uint16(b)
		if event != 1 && event != 2 {
			continue
		}
		if b[8] != 0 {
			return nil, fmt.Errorf("MGMT op 0x%04x status 0x%02x", op, b[8])
		}
		if event == 1 {
			return append([]byte{}, b[9:n]...), nil
		}
	}
	return nil, fmt.Errorf("MGMT op 0x%04x response timeout", op)
}

func requireHost() error {
	pid, err := os.ReadFile("/proc/1/comm")
	if err != nil || strings.TrimSpace(string(pid)) != "systemd" {
		return fmt.Errorf("HOST_REQUIRED: usar el host HAOS, no el complemento SSH")
	}
	return nil
}

func probeManagementSocket() error {
	// Binding alone succeeds with restricted MGMT access on some kernels.
	header := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var caps [2]unix.CapUserData
	if err := unix.Capget(&header, &caps[0]); err != nil {
		return fmt.Errorf("consultar capacidades: %w", err)
	}
	if caps[0].Effective&(1<<unix.CAP_NET_ADMIN) == 0 {
		return fmt.Errorf("falta la capacidad efectiva CAP_NET_ADMIN")
	}
	fd, err := managementSocket()
	if err != nil {
		return err
	}
	return unix.Close(fd)
}

func managementSocket() (int, error) {
	fd, err := unix.Socket(unix.AF_BLUETOOTH, unix.SOCK_RAW|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, 1)
	if err != nil {
		return -1, err
	}
	if err = unix.Bind(fd, &unix.SockaddrHCI{Dev: 0xffff, Channel: 3}); err != nil {
		unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

func advertise(ctx context.Context, duration time.Duration, noCoD bool, run func()) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	fd, e := managementSocket()
	if e != nil {
		return e
	}
	defer unix.Close(fd)
	request(fd, 0x003f, []byte{instance}) // retira un anuncio propio sobrante (instancia 1); error si no existe, se ignora
	f, e := request(fd, 0x003d, nil)
	for attempts := 0; e != nil || len(f) < 8 || f[7] != 0; attempts++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if attempts >= 6 {
			return fmt.Errorf("controller busy")
		}
		waitPairWindow(ctx, time.Second)
		f, e = request(fd, 0x003d, nil)
	}
	a, r := pairingAdvertisement(noCoD)
	b := make([]byte, 18)
	b[0] = 1
	le.PutUint32(b[1:], 1|1<<14)
	le.PutUint16(b[7:], uint16(duration/time.Second)+3)
	le.PutUint32(b[9:], 64)
	le.PutUint32(b[13:], 64)
	b[17] = 127
	if err := ctx.Err(); err != nil {
		return err
	}
	defer request(fd, 0x003f, []byte{instance})
	if _, e = request(fd, 0x0054, b); e != nil {
		return e
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, e = request(fd, 0x0055, advertisingData(a, r)); e != nil {
		return e
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	fmt.Printf("ADV_CONFIG instance=%d connectable=1 min_ms=%d max_ms=%d timeout_s=%d adv_bytes=%d scan_bytes=%d adv_sha=%s\n",
		1, 64, 64, duration/time.Second+3, len(a), len(r), advFingerprint(a, r))
	fmt.Println("Anuncio y scan response aceptados")
	run()
	return nil
}

// Linux 6.18 HCIGETCONNLIST, read-only, hci0. No report is printed for other peers.
func liveLEHandle(peer [6]byte) (uint16, bool, error) {
	f, e := unix.Socket(unix.AF_BLUETOOTH, unix.SOCK_RAW|unix.SOCK_CLOEXEC, 1)
	if e != nil {
		return 0, false, e
	}
	defer unix.Close(f)
	data := make([]byte, 4+32*16)
	le.PutUint16(data[2:4], 32)
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(f), uintptr(0x800448d4), uintptr(unsafe.Pointer(&data[0])))
	if errno != 0 {
		return 0, false, errno
	}
	for i, n := 0, int(le.Uint16(data[2:4])); i < n && i < 32; i++ {
		p := data[4+i*16 : 4+(i+1)*16]
		if p[8] == 0x80 && le.Uint16(p[10:12]) == 1 && string(p[2:8]) == string(peer[:]) {
			return le.Uint16(p[:2]), true, nil
		}
	}
	return 0, false, nil
}

func observeLink(mac net.HardwareAddr, reportOtherConnections ...bool) (func(), error) {
	fd, err := unix.Socket(unix.AF_BLUETOOTH, unix.SOCK_RAW|unix.SOCK_CLOEXEC, 1)
	if err != nil {
		return nil, err
	}
	if err = unix.Bind(fd, &unix.SockaddrHCI{Dev: 0xffff, Channel: 2}); err != nil {
		unix.Close(fd)
		return nil, err
	}
	d := &linkObserver{}
	if len(reportOtherConnections) > 0 {
		d.reportOtherConnections = reportOtherConnections[0]
	}
	liveLink = d
	for i := range d.peer {
		d.peer[i] = mac[5-i]
	}
	if handle, found, err := liveLEHandle(d.peer); err != nil {
		fmt.Println("HCI_EXISTING_LINK_QUERY_FAILED", err)
	} else if found {
		d.handle = handle
		d.tracked = true
		// A link that already existed will not emit a new CONNECTED event for
		// this process. Start its epoch at 1 so generation 0 stays reserved for
		// "no event seen yet"; subscriptions captured here are still trusted
		// through the explicit captured flag.
		d.generation.Store(1)
		fmt.Printf("LINK %d EXISTING_LE handle=0x%04x\n", time.Now().UnixMilli(), handle)
	}
	fmt.Println("HCI_MONITOR_READY (sin carga útil)")
	go func() {
		b := make([]byte, 4096)
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		for {
			ready, err := unix.Poll(fds, -1)
			if err == unix.EINTR {
				continue
			}
			if err != nil {
				d.monitorFailed.Store(true)
				fmt.Println("HCI_MONITOR_FAILED", err)
				return
			}
			if ready == 0 {
				continue
			}
			if fds[0].Revents&(unix.POLLERR|unix.POLLHUP|unix.POLLNVAL) != 0 {
				err := fmt.Errorf("HCI monitor poll revents=0x%x", fds[0].Revents)
				d.monitorFailed.Store(true)
				fmt.Println("HCI_MONITOR_FAILED", err)
				return
			}
			n, err := unix.Read(fd, b)
			if err == unix.EINTR || err == unix.EAGAIN || err == unix.EWOULDBLOCK {
				continue
			}
			if err != nil {
				d.monitorFailed.Store(true)
				fmt.Println("HCI_MONITOR_FAILED", err)
				return
			}
			if m := d.accept(b[:n]); m != "" {
				if strings.Contains(m, "ATT direction=TX") && (strings.HasSuffix(m, "opcode=0x1d") || strings.HasSuffix(m, "opcode=0x1b")) && len(b[:n]) >= 17 {
					m += fmt.Sprintf(" attr=0x%04x", le.Uint16(b[15:17]))
				}
				fmt.Printf("LINK %d %s\n", time.Now().UnixMilli(), m)
			}
		}
	}()
	return func() { unix.Close(fd) }, nil
}
