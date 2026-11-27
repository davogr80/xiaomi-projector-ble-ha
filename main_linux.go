package main

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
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
	peer, err := peerPath(os.Getenv("XIAOMI_BLE_PEER"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if len(os.Args) == 2 && os.Args[1] == "--check-config" {
		fmt.Println("PAIR_CONFIG_OK")
		return
	}
	if len(os.Args) != 1 {
		fmt.Fprintln(os.Stderr, "opción desconocida")
		os.Exit(2)
	}
	c, e := dbus.SystemBus()
	if e != nil {
		panic(e)
	}
	defer c.Close()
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
	char(ch, "2a4d", val{0}, "read", "notify")
	desc := ch + "/ref"
	add(desc, "org.bluez.GattDescriptor1", map[string]interface{}{"UUID": "2908", "Characteristic": ch, "Flags": []string{"read"}})
	c.Export(val{1, 1}, desc, "org.bluez.GattDescriptor1")
	dis := root + "/dis"
	pnp := dis + "/pnp"
	add(dis, "org.bluez.GattService1", map[string]interface{}{"UUID": "180a", "Primary": true})
	add(pnp, "org.bluez.GattCharacteristic1", map[string]interface{}{"UUID": "2a50", "Service": dis, "Flags": []string{"read"}})
	c.Export(val{2, 0x17, 0x27, 0xb8, 0x32, 0x16, 0x10}, pnp, "org.bluez.GattCharacteristic1")
	c.Export(o, root, "org.freedesktop.DBus.ObjectManager")
	b := c.Object("org.bluez", "/org/bluez/hci0")
	if e = b.Call("org.bluez.GattManager1.RegisterApplication", 0, root, map[string]dbus.Variant{}).Err; e != nil {
		panic(e)
	}
	defer b.Call("org.bluez.GattManager1.UnregisterApplication", 0, root)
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
	if e = advertise(); e != nil {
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

func advertise() error {
	fd, e := unix.Socket(unix.AF_BLUETOOTH, unix.SOCK_RAW|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, 1)
	if e != nil {
		return e
	}
	defer unix.Close(fd)
	if e = unix.Bind(fd, &unix.SockaddrHCI{Dev: 0xffff, Channel: 3}); e != nil {
		return e
	}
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
	le.PutUint16(b[7:], 83)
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
	time.Sleep(80 * time.Second)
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
