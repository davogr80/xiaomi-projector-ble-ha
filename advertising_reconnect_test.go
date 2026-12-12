package main

import (
	"bytes"
	"testing"
)

func TestReconnectAdvertisementDropsHOGPUUIDOnly(t *testing.T) {
	ad, rsp := reconnectAdvertisement()
	if bytes.Contains(ad, []byte{0x03, 0x03, 0x12, 0x18}) {
		t.Fatal("HOGP UUID must not be advertised on reconnect")
	}
	if !bytes.Contains(ad, []byte{0x02, 0x01, 0x05}) || !bytes.Contains(ad, []byte("MI RC")) {
		t.Fatalf("flags/name lost: %x", ad)
	}
	if !bytes.Equal(rsp, verifiedScanRsp()) {
		t.Fatal("scan response must stay unchanged")
	}
	if len(ad) != len(verifiedAdvData())-4 {
		t.Fatalf("len=%d", len(ad))
	}
}
