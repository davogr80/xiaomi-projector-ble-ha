package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/godbus/dbus/v5"
)

// runInspect is strictly read-only: it queries BlueZ and prints the facts that
// matter for HID classification (Appearance, Class of Device, UUIDs,
// Modalias). It does not advertise, register GATT, pair, disconnect or write
// anything.
//
// It exists to answer the question "why does the Xiaomi UI show a remote icon
// for the original remote but not for the Pi?" with data instead of a guess.
// The Android side of the comparison must be collected separately (see
// docs/daemon.md) because this program never talks to Android.
func runInspect(peer dbus.ObjectPath) {
	c, err := dbus.SystemBus()
	if err != nil {
		fmt.Fprintln(os.Stderr, "INSPECT_DBUS_FAILED:", err)
		os.Exit(2)
	}
	defer c.Close()

	all, err := bluezObjects(c)
	if err != nil {
		fmt.Fprintln(os.Stderr, "INSPECT_BLUEZ_FAILED:", err)
		os.Exit(2)
	}
	fmt.Printf("INSPECT_GATT_PLAN nodes=%d extra=false uuids=%s\n", len(hidProfileNodes(false)), plannedUUIDs(false))
	fmt.Printf("INSPECT_GATT_PLAN_EXTRA nodes=%d uuids=%s\n", len(hidProfileNodes(true)), plannedUUIDs(true))

	if adapter, ok := all["/org/bluez/hci0"]["org.bluez.Adapter1"]; ok {
		fmt.Printf("INSPECT_LOCAL_ADAPTER address_type=%v class=%s\n",
			adapter["AddressType"].Value(), classString(adapter["Class"].Value()))
	} else {
		fmt.Println("INSPECT_LOCAL_ADAPTER unavailable")
	}

	d := all[peer]["org.bluez.Device1"]
	if d == nil {
		fmt.Println("INSPECT_PEER_UNKNOWN")
		return
	}
	fmt.Printf("INSPECT_PEER Paired=%v Bonded=%v Connected=%v ServicesResolved=%v\n",
		d["Paired"].Value(), d["Bonded"].Value(), d["Connected"].Value(), d["ServicesResolved"].Value())
	fmt.Printf("INSPECT_PEER_CLASS class=%s appearance=%s modalias=%s\n",
		classString(d["Class"].Value()), classString(d["Appearance"].Value()), stringValue(d["Modalias"].Value()))
	uuids := uuidList(d["UUIDs"].Value())
	fmt.Printf("INSPECT_PEER_UUIDS count=%d uuids=%s\n", len(uuids), strings.Join(uuids, ","))
	fmt.Printf("INSPECT_PEER_HID service_1812=%v battery_180f=%v device_info_180a=%v\n",
		contains(uuids, "00001812-0000-1000-8000-00805f9b34fb"),
		contains(uuids, "0000180f-0000-1000-8000-00805f9b34fb"),
		contains(uuids, "0000180a-0000-1000-8000-00805f9b34fb"))

	// Connected peers are counted, not listed: the object path contains the
	// peer address and this program does not print addresses.
	peers := 0
	for _, ifaces := range all {
		if ifaces["org.bluez.Device1"]["Connected"].Value() == true {
			peers++
		}
	}
	fmt.Printf("INSPECT_CONNECTED_PEERS count=%d\n", peers)
	fmt.Println("INSPECT_DONE (sin cambios de radio, sin anuncio, sin GATT, sin emparejar)")
}

func plannedUUIDs(extra bool) string {
	var out []string
	for _, n := range hidProfileNodes(extra) {
		out = append(out, n.UUID)
	}
	return strings.Join(out, ",")
}

func contains(list []string, want string) bool {
	for _, v := range list {
		if strings.EqualFold(v, want) {
			return true
		}
	}
	return false
}

func stringValue(v interface{}) string {
	if s, ok := v.(string); ok && s != "" {
		return s
	}
	return "unavailable"
}

func classString(v interface{}) string {
	switch n := v.(type) {
	case uint16:
		return fmt.Sprintf("0x%04x", n)
	case uint32:
		return fmt.Sprintf("0x%06x", n&0xffffff)
	default:
		return "unavailable"
	}
}

func uuidList(v interface{}) []string {
	list, _ := v.([]string)
	return list
}
