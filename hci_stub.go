//go:build !linux

package main

// Non-Linux stubs. The daemon's HCI/MGMT paths are Linux-only by design
// (AF_BLUETOOTH, SockaddrHCI, SYS_IOCTL). Keeping the same signatures lets the
// rest of the package compile and run under `go test -race` on macOS; nothing
// here pretends to work, and every call fails closed.

import (
	"fmt"
	"net"
	"os"
)

// main exists only so `go build` succeeds on darwin. The real entry point is
// Linux-only: this program is deployed on the HAOS host.
func main() {
	fmt.Fprintln(os.Stderr, "HOGPD_UNSUPPORTED_PLATFORM: este binario solo funciona en Linux (host HAOS)")
	os.Exit(2)
}

var errNoHCI = fmt.Errorf("HCI MGMT no disponible fuera de Linux")

func managementSocket() (int, error) { return -1, errNoHCI }

func request(int, uint16, []byte) ([]byte, error) { return nil, errNoHCI }

func observeLink(net.HardwareAddr, ...bool) (func(), error) { return nil, errNoHCI }
