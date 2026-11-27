package main

import "errors"

func arrowAllowed(subscribed, bonded bool, peer string, connected []string) bool {
	return subscribed && bonded && peer != "" && len(connected) == 1 && connected[0] == peer
}

func arrowRight(emit func([]byte) error, wait func()) error {
	return keyboardReport(0x4f, emit, wait)
}

func keyboardReport(usage byte, emit func([]byte) error, wait func()) error {
	return keyboardReportTracked(usage, emit, wait, nil)
}

func keyboardReportTracked(usage byte, emit func([]byte) error, wait func(), pressAccepted func()) error {
	press := emit([]byte{0, 0, usage, 0, 0, 0, 0, 0})
	if press == nil && pressAccepted != nil {
		pressAccepted()
	}
	wait()
	release := emit(make([]byte, 8))
	return errors.Join(press, release)
}
