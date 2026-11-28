package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	adbCommandLimit = 5 * time.Second
	adbPollInterval = 700 * time.Millisecond
)

// validateADBTarget restricts the ADB transport to an explicit local IPv4
// endpoint. The peer MAC remains the independent BlueZ authorization boundary.
func validateADBTarget(target string) error {
	host, portText, err := net.SplitHostPort(target)
	if err != nil || host == "" {
		return fmt.Errorf("adb-target debe ser una IPv4 privada y un puerto")
	}
	ip := net.ParseIP(host)
	port, portErr := strconv.Atoi(portText)
	if ip == nil || ip.To4() == nil || (!ip.IsPrivate() && !ip.IsLoopback()) || portErr != nil || port < 1 || port > 65535 {
		return fmt.Errorf("adb-target debe ser una IPv4 privada y un puerto válido")
	}
	return nil
}

// parseAndroidPasskeyXML extracts a single unambiguous six-digit text value
// from UIAutomator's streamed hierarchy. It never logs or persists the XML.
func parseAndroidPasskeyXML(output []byte) (uint32, error) {
	start := bytes.Index(output, []byte("<hierarchy"))
	if start < 0 {
		return 0, fmt.Errorf("UIAutomator hierarchy missing")
	}
	const rootEnd = "</hierarchy>"
	relEnd := bytes.Index(output[start:], []byte(rootEnd))
	if relEnd < 0 {
		return 0, fmt.Errorf("UIAutomator hierarchy incomplete")
	}
	hierarchy := output[start : start+relEnd+len(rootEnd)]
	decoder := xml.NewDecoder(bytes.NewReader(hierarchy))
	candidates := make(map[uint32]struct{})
	for {
		tok, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("UIAutomator hierarchy invalid")
		}
		el, ok := tok.(xml.StartElement)
		if !ok || el.Name.Local != "node" {
			continue
		}
		for _, attr := range el.Attr {
			if attr.Name.Local != "text" {
				continue
			}
			text := strings.Map(func(r rune) rune {
				if unicode.IsSpace(r) {
					return -1
				}
				return r
			}, attr.Value)
			n, err := parsePasskeyDigits(text)
			if err == nil {
				candidates[uint32(n)] = struct{}{}
			}
		}
	}
	if len(candidates) != 1 {
		return 0, fmt.Errorf("UIAutomator did not expose one unambiguous passkey")
	}
	for n := range candidates {
		return n, nil
	}
	return 0, fmt.Errorf("UIAutomator passkey missing")
}

func runADB(ctx context.Context, timeout time.Duration, args ...string) ([]byte, error) {
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, "adb", args...)
	cmd.Stderr = io.Discard
	output, err := cmd.Output()
	if err != nil {
		clear(output)
		return nil, fmt.Errorf("ADB command failed")
	}
	return output, nil
}

// readPasskeyADB connects only to the configured target and polls UIAutomator
// until the pairing deadline. The hierarchy is streamed through stdout (not a
// device file), parsed in memory, and its byte buffer is cleared immediately.
func readPasskeyADB(target string, timeout time.Duration, cancel <-chan struct{}) (uint32, error) {
	if err := validateADBTarget(target); err != nil {
		return 0, err
	}
	if timeout <= 0 {
		return 0, fmt.Errorf("passkey timeout")
	}

	ctx, stop := context.WithCancel(context.Background())
	finished := make(chan struct{})
	go func() {
		select {
		case <-cancel:
			stop()
		case <-finished:
		}
	}()
	defer func() {
		close(finished)
		stop()
	}()

	deadline := time.Now().Add(timeout)
	connectTimeout := min(adbCommandLimit, time.Until(deadline))
	connected, err := runADB(ctx, connectTimeout, "connect", target)
	clear(connected)
	if err != nil {
		return 0, fmt.Errorf("ADB connection failed")
	}

	for {
		if ctx.Err() != nil {
			return 0, fmt.Errorf("ADB passkey read cancelled")
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return 0, fmt.Errorf("passkey timeout")
		}
		output, readErr := runADB(ctx, min(adbCommandLimit, remaining), "-s", target, "shell", "uiautomator", "dump", "/dev/stdout")
		if readErr == nil {
			passkey, parseErr := parseAndroidPasskeyXML(output)
			clear(output)
			if parseErr == nil {
				return passkey, nil
			}
		} else {
			clear(output)
		}

		pause := min(adbPollInterval, time.Until(deadline))
		if pause <= 0 {
			return 0, fmt.Errorf("passkey timeout")
		}
		timer := time.NewTimer(pause)
		select {
		case <-ctx.Done():
			timer.Stop()
			return 0, fmt.Errorf("ADB passkey read cancelled")
		case <-timer.C:
		}
	}
}
