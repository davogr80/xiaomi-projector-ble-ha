package main

import (
	"fmt"
	"sync/atomic"

	"github.com/godbus/dbus/v5"
)

type arrowReport struct {
	sender     dbus.Sender
	subscribed atomic.Bool
	// onStart/onStop are optional hooks for the persistent daemon. They let it
	// stamp the link generation at the moment BlueZ accepts the subscription.
	onStart func()
	onStop  func()
}

func (*arrowReport) ReadValue(map[string]dbus.Variant) ([]byte, *dbus.Error) {
	return make([]byte, 8), nil
}
func (r *arrowReport) StartNotify(sender dbus.Sender) *dbus.Error {
	if sender != r.sender {
		return dbus.NewError("org.bluez.Error.NotAuthorized", nil)
	}
	r.subscribed.Store(true)
	if r.onStart != nil {
		r.onStart()
	}
	fmt.Println("HOGP_SUBSCRIBED")
	return nil
}
func (r *arrowReport) StopNotify(sender dbus.Sender) *dbus.Error {
	if sender != r.sender {
		return dbus.NewError("org.bluez.Error.NotAuthorized", nil)
	}
	r.subscribed.Store(false)
	if r.onStop != nil {
		r.onStop()
	}
	return nil
}
