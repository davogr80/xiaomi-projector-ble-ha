package main

import (
	"context"
	"time"

	"github.com/godbus/dbus/v5"
)

func bluezObjects(c *dbus.Conn) (map[dbus.ObjectPath]map[string]map[string]dbus.Variant, error) {
	// godbus decodes a{oa{sa{sv}}} as this exact map, not the named map used to export GATT.
	var all map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := c.Object("org.bluez", "/").CallWithContext(ctx, "org.freedesktop.DBus.ObjectManager.GetManagedObjects", 0).Store(&all)
	return all, err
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

func bluezNameOwner(c *dbus.Conn) (string, error) {
	var owner string
	err := c.BusObject().Call("org.freedesktop.DBus.GetNameOwner", 0, "org.bluez").Store(&owner)
	return owner, err
}
