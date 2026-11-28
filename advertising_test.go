package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"testing"
)

func TestDaemonAdvertisingNeverExpires(t *testing.T) {
	params := daemonAdvertisingParams()
	if len(params) != 18 {
		t.Fatalf("longitud=%d", len(params))
	}
	if params[0] != advInstance {
		t.Fatalf("instancia=%d", params[0])
	}
	flags := uint32(params[1]) | uint32(params[2])<<8 | uint32(params[3])<<16 | uint32(params[4])<<24
	if flags&advFlagConnectable == 0 {
		t.Error("falta el bit conectable")
	}
	if flags&advFlagTimeoutUsed == 0 {
		t.Error("falta el bit 13 (Timeout usado): el campo se ignoraría")
	}
	if flags&advFlagInterval == 0 {
		t.Error("falta el bit 14 (intervalo usado)")
	}
	if got := advertisingTimeout(params); got != 0 {
		t.Fatalf("timeout=%d, quiero 0 (sin caducidad)", got)
	}
}

func TestAdvertisingDataMatchesVerifiedPayload(t *testing.T) {
	ad := verifiedAdvData()
	rsp := verifiedScanRsp()
	data := advertisingData(ad, rsp)
	if len(data) != 3+len(ad)+len(rsp) {
		t.Fatalf("longitud=%d", len(data))
	}
	if data[0] != advInstance || int(data[1]) != len(ad) || int(data[2]) != len(rsp) {
		t.Fatalf("cabecera=% x", data[:3])
	}
	if !bytes.Equal(data[3:3+len(ad)], ad) || !bytes.Equal(data[3+len(ad):], rsp) {
		t.Fatal("los payloads no coinciden")
	}
	// The verified AD carries flags + the 0x1812 service data and the scan
	// response carries the local name. Appearance (AD type 0x19) is NOT set;
	// adding it is a separate, measured experiment (see docs/daemon.md).
	if ad[0] != 0x02 || ad[1] != 0x01 {
		t.Fatalf("AD flags inesperados: % x", ad[:2])
	}
	for i := 0; i+1 < len(ad); i++ {
		if ad[i] == 0x19 {
			t.Fatalf("el AD verificado no llevaba Appearance, byte %d", i)
		}
	}
}

func TestLegacyAdvertisingFallbackStillHasNoExpiry(t *testing.T) {
	params := legacyAdvertisingParams()
	flags := uint32(params[1]) | uint32(params[2])<<8 | uint32(params[3])<<16 | uint32(params[4])<<24
	if flags&advFlagTimeoutUsed != 0 {
		t.Fatal("el fallback no debe declarar Timeout")
	}
	// The Timeout field is ignored in this form; the kernel default is "no
	// expiration", and the field says 0 anyway.
	if advertisingTimeout(params) != 0 {
		t.Fatalf("timeout=%d", advertisingTimeout(params))
	}
	if flags&advFlagConnectable == 0 || flags&advFlagInterval == 0 {
		t.Fatalf("flags=0x%08x", flags)
	}
}

func TestAdvertisingDataRejectsOversize(t *testing.T) {
	if advertisingData(make([]byte, 256), nil) != nil {
		t.Fatal("aceptó un AD de 256 bytes")
	}
}

func TestAdvertisingTimeoutHelperRejectsBadLength(t *testing.T) {
	if got := advertisingTimeout([]byte{1}); got != 0xffff {
		t.Fatalf("timeout=%d", got)
	}
}

// The fingerprint is what lets a field log prove that the payload used today is
// the one verified on 2026-11-27 without printing addresses or key material.
func TestAdvFingerprintPinsTheVerifiedPayload(t *testing.T) {
	ad, scanRsp := pairingAdvertisement(false)
	const want = "7774d8e8cc1b6e107d0ab640202797811168c34097323295794ea800fa534a99"
	if got := fmt.Sprintf("%x", sha256.Sum256(append(ad, scanRsp...))); got != want {
		t.Fatalf("SHA-256=%s, quiero %s", got, want)
	}
	if got := advFingerprint(ad, scanRsp); got != want[:8] {
		t.Fatalf("adv_sha=%q, quiero %q", got, want[:8])
	}
}

func TestPairingAdvertisementWithoutClassOfDevice(t *testing.T) {
	ad, scanRsp := pairingAdvertisement(true)
	if got := fmt.Sprintf("%x", ad); got != "02010503ff000006084d4920524303031218020a00" {
		t.Fatalf("anuncio sin CoD=%s", got)
	}
	if !bytes.Equal(scanRsp, verifiedScanRsp()) || advFingerprint(ad, scanRsp) == "7774d8e8" {
		t.Fatal("la respuesta de escaneo debe conservarse y adv_sha debe cambiar")
	}
}
