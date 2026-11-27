package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/hex"
	"flag"
	"fmt"
	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type props map[string]dbus.Variant
type objects map[dbus.ObjectPath]map[string]props

func (o objects) GetManagedObjects() (objects, *dbus.Error)        { return o, nil }
func (p props) GetAll(string) (props, *dbus.Error)                 { return p, nil }
func (p props) Get(_ string, n string) (dbus.Variant, *dbus.Error) { return p[n], nil }
func (p props) Release() *dbus.Error                               { return nil }

type val []byte

func (v val) ReadValue(map[string]dbus.Variant) ([]byte, *dbus.Error) { return v, nil }
func (v val) StartNotify() *dbus.Error                                { return nil }
func (v val) StopNotify() *dbus.Error                                 { return nil }
func main() {
	mode := flag.String("mode", "pair", "pair, arrow, observe o power-trial")
	checkConfig := flag.Bool("check-config", false, "validar parámetros sin tocar BlueZ")
	checkHost := flag.Bool("check-host", false, "sondear acceso HCI MGMT en el host sin enviar comandos")
	checkBlueZ := flag.Bool("check-bluez", false, "consultar solo el estado del Xiaomi en BlueZ")
	flag.Parse()
	if flag.NArg() != 0 || (*mode != "pair" && *mode != "arrow" && *mode != "observe" && *mode != "power-trial") {
		fmt.Fprintln(os.Stderr, "modo inválido: usa pair, arrow, observe o power-trial")
		os.Exit(2)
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
	if !*checkBlueZ || *checkHost {
		if err := requireHost(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	if *checkHost {
		fd, err := managementSocket()
		if err != nil {
			fmt.Fprintln(os.Stderr, "HCI MGMT:", err)
			os.Exit(2)
		}
		unix.Close(fd)
		fmt.Println("HOST_MGMT_OK")
		return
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
	if *mode == "power-trial" {
		all, err := bluezObjects(c)
		if err != nil {
			panic(err)
		}
		d := all[peer]["org.bluez.Device1"]
		adapter := all["/org/bluez/hci0"]["org.bluez.Adapter1"]
		if d["Paired"].Value() != true || d["Bonded"].Value() != true || adapter["Powered"].Value() != true || adapter["Pairable"].Value() != false {
			fmt.Fprintln(os.Stderr, "POWER_TRIAL_PRECHECK_FAILED")
			os.Exit(2)
		}
	}
	if *mode == "observe" || *mode == "power-trial" {
		mac, _ := net.ParseMAC(address)
		stop, err := observeLink(mac)
		if err != nil {
			panic(err)
		}
		defer stop()
	}
	o := objects{}
	root := dbus.ObjectPath("/hogp")
	svc := root + "/hid"
	ch := svc + "/report"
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
	if err := c.Export(pnpValue{peer: peer, trace: *mode == "observe"}, pnp, "org.bluez.GattCharacteristic1"); err != nil {
		panic(err)
	}
	c.Export(o, root, "org.freedesktop.DBus.ObjectManager")
	b := c.Object("org.bluez", "/org/bluez/hci0")
	if e = b.Call("org.bluez.GattManager1.RegisterApplication", 0, root, map[string]dbus.Variant{}).Err; e != nil {
		panic(e)
	}
	defer b.Call("org.bluez.GattManager1.UnregisterApplication", 0, root)
	if *mode != "power-trial" {
		ap := dbus.ObjectPath("/pairing_trial_agent")
		if e = c.Export(&pairAgent{peer: peer}, ap, "org.bluez.Agent1"); e != nil {
			panic(e)
		}
		am := c.Object("org.bluez", "/org/bluez")
		if e = am.Call("org.bluez.AgentManager1.RegisterAgent", 0, ap, "KeyboardDisplay").Err; e != nil {
			panic(e)
		}
		defer am.Call("org.bluez.AgentManager1.UnregisterAgent", 0, ap)
		if e = am.Call("org.bluez.AgentManager1.RequestDefaultAgent", 0, ap).Err; e != nil {
			panic(e)
		}
		fmt.Println("AGENT_READY KeyboardDisplay")
	}
	duration := 110 * time.Second
	if *mode == "pair" {
		duration = 80 * time.Second
	}
	if *mode == "power-trial" {
		duration = 65 * time.Second
	}
	if e = advertise(duration, func() {
		switch *mode {
		case "arrow":
			runArrowWindow(c, ch, peer, report, duration)
		case "power-trial":
			runPowerWindow(c, ch, peer, report, duration)
		case "observe":
			fmt.Println("OBSERVE_ONLY_NO_INPUT")
			time.Sleep(duration)
		default:
			time.Sleep(duration)
		}
	}); e != nil {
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

func advertise(duration time.Duration, run func()) error {
	fd, e := managementSocket()
	if e != nil {
		return e
	}
	defer unix.Close(fd)
	f, e := request(fd, 0x003d, nil)
	if e != nil {
		return e
	}
	if len(f) < 8 || f[7] != 0 {
		return fmt.Errorf("controller busy")
	}
	a, _ := hex.DecodeString("02010503ff000006084d4920524303031218040d040500020a00")
	r, _ := hex.DecodeString("1c09e5b08fe7b1b3e8939de78999e8afade99fb3e981a5e68ea7e599a8")
	b := make([]byte, 18)
	b[0] = 1
	le.PutUint32(b[1:], 1|1<<14)
	le.PutUint16(b[7:], uint16(duration/time.Second)+3)
	le.PutUint32(b[9:], 64)
	le.PutUint32(b[13:], 64)
	b[17] = 127
	if _, e = request(fd, 0x0054, b); e != nil {
		return e
	}
	defer request(fd, 0x003f, []byte{1})
	if _, e = request(fd, 0x0055, append(append([]byte{1, byte(len(a)), byte(len(r))}, a...), r...)); e != nil {
		return e
	}
	fmt.Println("Anuncio y scan response aceptados")
	run()
	return nil
}

type pairAgent struct {
	peer   dbus.ObjectPath
	once   sync.Once
	mu     sync.Mutex
	cancel chan struct{}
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
func (a *pairAgent) RequestPasskey(d dbus.ObjectPath) (uint32, *dbus.Error) {
	reject := dbus.NewError("org.bluez.Error.Rejected", nil)
	if d != a.peer {
		return 0, reject
	}
	allowed := false
	a.once.Do(func() { allowed = true })
	if !allowed {
		return 0, reject
	}
	cancel := make(chan struct{})
	a.mu.Lock()
	a.cancel = cancel
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		if a.cancel == cancel {
			a.cancel = nil
		}
		a.mu.Unlock()
	}()
	fmt.Println("LOCAL_PASSKEY_REQUIRED")
	answer := make(chan uint32, 1)
	go func() {
		in := bufio.NewScanner(os.Stdin)
		if in.Scan() {
			s := in.Text()
			if len(s) == 6 {
				n, e := parsePasskey(s)
				if e == nil {
					answer <- uint32(n)
					return
				}
			}
		}
		close(answer)
	}()
	select {
	case n, ok := <-answer:
		if ok {
			select {
			case <-cancel:
				return 0, reject
			default:
			}
			fmt.Println("LOCAL_PASSKEY_SUBMITTED")
			return n, nil
		}
	case <-cancel:
	case <-time.After(29 * time.Second):
	}
	fmt.Println("LOCAL_PASSKEY_NOT_SUBMITTED")
	return 0, reject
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

type arrowReport struct {
	sender     dbus.Sender
	subscribed atomic.Bool
}

func (*arrowReport) ReadValue(map[string]dbus.Variant) ([]byte, *dbus.Error) {
	return make([]byte, 8), nil
}
func (r *arrowReport) StartNotify(sender dbus.Sender) *dbus.Error {
	if sender != r.sender {
		return dbus.NewError("org.bluez.Error.NotAuthorized", nil)
	}
	r.subscribed.Store(true)
	fmt.Println("HOGP_SUBSCRIBED")
	return nil
}
func (r *arrowReport) StopNotify(sender dbus.Sender) *dbus.Error {
	if sender != r.sender {
		return dbus.NewError("org.bluez.Error.NotAuthorized", nil)
	}
	r.subscribed.Store(false)
	return nil
}
func bluezObjects(c *dbus.Conn) (map[dbus.ObjectPath]map[string]map[string]dbus.Variant, error) {
	// godbus decodes a{oa{sa{sv}}} as this exact map, not the named map used to export GATT.
	var all map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := c.Object("org.bluez", "/").CallWithContext(ctx, "org.freedesktop.DBus.ObjectManager.GetManagedObjects", 0).Store(&all)
	return all, err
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
		err := keyboardReport(0x66, func(v []byte) error {
			return c.Emit(ch, "org.freedesktop.DBus.Properties.PropertiesChanged", "org.bluez.GattCharacteristic1", map[string]dbus.Variant{"Value": dbus.MakeVariant(v)}, []string{})
		}, func() { time.Sleep(125 * time.Millisecond) })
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

func observeLink(mac net.HardwareAddr) (func(), error) {
	fd, err := unix.Socket(unix.AF_BLUETOOTH, unix.SOCK_RAW|unix.SOCK_CLOEXEC, 1)
	if err != nil {
		return nil, err
	}
	if err = unix.Bind(fd, &unix.SockaddrHCI{Dev: 0xffff, Channel: 2}); err != nil {
		unix.Close(fd)
		return nil, err
	}
	d := linkObserver{}
	for i := range d.peer {
		d.peer[i] = mac[5-i]
	}
	fmt.Println("HCI_MONITOR_READY (sin carga útil)")
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := unix.Read(fd, b)
			if err == unix.EINTR {
				continue
			}
			if err != nil {
				return
			}
			if m := d.accept(b[:n]); m != "" {
				fmt.Printf("LINK %d %s\n", time.Now().UnixMilli(), m)
			}
		}
	}()
	return func() { unix.Close(fd) }, nil
}
