//go:build linux

package main

import (
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	AF_BLUETOOTH     = 31
	BTPROTO_HCI      = 1
	HCI_CHANNEL_USER = 1
	SOL_HCI          = 0
	HCI_DATA_DIR     = 1
)

type sockaddrHCI struct {
	Family  uint16
	Dev     uint16
	Channel uint16
}

func bindUserChannel(devID int) (int, error) {
	fd, err := syscall.Socket(AF_BLUETOOTH, syscall.SOCK_RAW, BTPROTO_HCI)
	if err != nil {
		return -1, err
	}
	sa := sockaddrHCI{Family: AF_BLUETOOTH, Dev: uint16(devID), Channel: HCI_CHANNEL_USER}
	_, _, errno := syscall.Syscall(syscall.SYS_BIND, uintptr(fd), uintptr(unsafe.Pointer(&sa)), unsafe.Sizeof(sa))
	if errno != 0 {
		syscall.Close(fd)
		return -1, errno
	}
	return fd, nil
}

// sendCmd writes one command packet to the raw HCI socket. Writes interrupted by a signal are
// retried until the write lands or genuinely fails; without this loop a SIGCHLD/SIGALRM landing
// mid-write would report EINTR and lose a parameter/data/enable command silently.
func sendCmd(fd int, opcode uint16, params []byte) error {
	pkt := make([]byte, 0, 4+len(params))
	pkt = append(pkt, 0x01) // HCI command packet type
	pkt = append(pkt, byte(opcode&0xff), byte(opcode>>8))
	pkt = append(pkt, byte(len(params)))
	pkt = append(pkt, params...)
	for {
		_, err := syscall.Write(fd, pkt)
		if err == syscall.EINTR {
			continue
		}
		return err
	}
}

func readEvent(fd int, timeout time.Duration) ([]byte, error) {
	buf := make([]byte, 256)
	fdset := &syscall.FdSet{}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		fdset.Bits[fd/64] |= 1 << (uint(fd) % 64)
		tv := syscall.NsecToTimeval(int64(50 * time.Millisecond))
		n, err := syscall.Select(fd+1, fdset, nil, nil, &tv)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return nil, err
		}
		if n > 0 {
			nr, err := syscall.Read(fd, buf)
			if err == syscall.EINTR {
				continue
			}
			if err != nil {
				return nil, err
			}
			if nr == 0 {
				continue // spurious readiness; keep waiting for a real event until the deadline
			}
			return buf[:nr], nil
		}
	}
	return nil, fmt.Errorf("timeout")
}

func writeBDAddr(fd int, macLE []byte) error {
	if err := sendCmd(fd, 0xFC01, macLE); err != nil {
		return err
	}
	ev, err := readEvent(fd, 2*time.Second)
	if err != nil {
		return err
	}
	fmt.Printf("WRITE_BDADDR_EVENT % x\n", ev)
	rc, identified := hciEventStatus(ev)
	if !identified || rc != 0 {
		// Unknown frame layout or an explicit nonzero status: surface what was seen so the log keeps
		// both the parsed code and the raw bytes when a controller answers with an exotic encoding.
		fmt.Printf("WRITE_BDADDR_STATUS identified=%v rc=0x%02X\n", identified, rc)
	}
	if rc != 0 {
		return fmt.Errorf("controller rejected address (status=0x%02X)", rc)
	}
	return nil
}

func main() {
	devIdx := 0
	if raw := strings.TrimSpace(os.Getenv("XIAOMI_WAKE_DEV_IDX")); raw != "" {
		n, err := devIndexFromEnv(raw)
		if err != nil {
			fmt.Println("ERROR invalid XIAOMI_WAKE_DEV_IDX", err)
			os.Exit(1)
		}
		devIdx = n
	}
	originalMAC := strings.TrimSpace(os.Getenv("XIAOMI_WAKE_ORIGINAL_MAC"))
	if originalMAC == "" {
		fmt.Println("ERROR missing XIAOMI_WAKE_ORIGINAL_MAC")
		os.Exit(1)
	}
	if _, err := reverseMAC(originalMAC); err != nil {
		fmt.Println("ERROR invalid XIAOMI_WAKE_ORIGINAL_MAC")
		os.Exit(1)
	}
	payloadHex := "02010503ff000106084d4920524303031218040d040500020a0004fe980545"
	burst := 12 * time.Second
	if len(os.Args) > 1 && os.Args[1] == "restore" {
		fd, err := bindUserChannel(devIdx)
		if err != nil {
			fmt.Println("BIND_FAIL", err)
			os.Exit(1)
		}
		defer syscall.Close(fd)
		time.Sleep(200 * time.Millisecond)
		origLE, err := reverseMAC(originalMAC)
		if err != nil {
			fmt.Println("RESTORE_FAIL invalid original address")
			os.Exit(1)
		}
		if err := writeBDAddr(fd, origLE); err != nil {
			fmt.Println("RESTORE_FAIL", err)
			os.Exit(1)
		}
		fmt.Println("RESTORE_OK")
		return
	}

	remoteMAC := strings.TrimSpace(os.Getenv("XIAOMI_WAKE_REMOTE_MAC"))
	if remoteMAC == "" {
		fmt.Println("ERROR missing XIAOMI_WAKE_REMOTE_MAC")
		os.Exit(1)
	}
	if _, err := reverseMAC(remoteMAC); err != nil {
		fmt.Println("ERROR invalid XIAOMI_WAKE_REMOTE_MAC")
		os.Exit(1)
	}

	payload, err := hex.DecodeString(payloadHex)
	if err != nil {
		fmt.Println("PAYLOAD_DECODE_FAIL", err)
		os.Exit(1)
	}
	if len(payload) > 31 {
		fmt.Println("PAYLOAD_TOO_LONG", len(payload))
		os.Exit(1)
	}
	fmt.Println("PAYLOAD_LEN", len(payload))

	fd, err := bindUserChannel(devIdx)
	if err != nil {
		fmt.Println("BIND_FAIL", err)
		os.Exit(1)
	}
	defer syscall.Close(fd)
	time.Sleep(300 * time.Millisecond)

	remoteLE, err := reverseMAC(remoteMAC)
	if err != nil {
		fmt.Println("MAC_FAIL", err)
		os.Exit(1)
	}
	if err := writeBDAddr(fd, remoteLE); err != nil {
		fmt.Println("SPOOF_FAIL", err)
		os.Exit(1)
	}
	fmt.Println("SPOOFED_ADDR_OK")

	// LE Set Advertising Parameters (opcode 0x2006)
	advParams := make([]byte, 15)
	advParams[0] = 0xA0 // interval min = 160 * 0.625ms = 100ms
	advParams[1] = 0x00
	advParams[2] = 0xA0 // interval max = 100ms
	advParams[3] = 0x00
	advParams[4] = 0x03 // ADV_NONCONN_IND
	advParams[5] = 0x00 // own address type: public
	advParams[6] = 0x00 // direct address type
	// bytes 7-12 direct address = 0
	advParams[13] = 0x07 // channel map: all 3
	advParams[14] = 0x00 // filter policy
	if err := sendCmd(fd, 0x2006, advParams); err != nil {
		fmt.Println("SETPARAMS_SEND_FAIL", err)
		os.Exit(1)
	}
	ev, err := readEvent(fd, 2*time.Second)
	if err != nil {
		fmt.Println("SETPARAMS_EVENT_FAIL", err)
	} else {
		fmt.Printf("SETPARAMS_EVENT % x\n", ev)
	}

	// LE Set Advertising Data (opcode 0x2008): length byte + 31 bytes (zero padded)
	advData := make([]byte, 32)
	advData[0] = byte(len(payload))
	copy(advData[1:], payload)
	if err := sendCmd(fd, 0x2008, advData); err != nil {
		fmt.Println("SETDATA_SEND_FAIL", err)
		os.Exit(1)
	}
	ev, err = readEvent(fd, 2*time.Second)
	if err != nil {
		fmt.Println("SETDATA_EVENT_FAIL", err)
	} else {
		fmt.Printf("SETDATA_EVENT % x\n", ev)
	}

	// LE Set Advertising Enable (opcode 0x200A): enable=1
	if err := sendCmd(fd, 0x200A, []byte{0x01}); err != nil {
		fmt.Println("ENABLE_SEND_FAIL", err)
		os.Exit(1)
	}
	ev, err = readEvent(fd, 2*time.Second)
	if err != nil {
		fmt.Println("ENABLE_EVENT_FAIL", err)
	} else {
		fmt.Printf("ENABLE_EVENT % x\n", ev)
	}
	fmt.Println("ADVERTISING_ON")

	time.Sleep(burst)

	// disable
	if err := sendCmd(fd, 0x200A, []byte{0x00}); err != nil {
		fmt.Println("DISABLE_SEND_FAIL", err)
	}
	ev, err = readEvent(fd, 2*time.Second)
	if err == nil {
		fmt.Printf("DISABLE_EVENT % x\n", ev)
	}
	fmt.Println("ADVERTISING_OFF")

	origLE, err := reverseMAC(originalMAC)
	if err != nil {
		fmt.Println("RESTORE_FAIL invalid original address")
		os.Exit(1)
	}
	if err := writeBDAddr(fd, origLE); err != nil {
		fmt.Println("RESTORE_FAIL", err)
		os.Exit(1)
	}
	fmt.Println("RESTORE_OK DONE")
}
