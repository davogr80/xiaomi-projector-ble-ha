package main

import "testing"

func TestPeerPath(t *testing.T) {
	p, e := peerPath("02:aa:bb:cc:dd:ee")
	if e != nil || p != "/org/bluez/hci0/dev_02_AA_BB_CC_DD_EE" {
		t.Fatal("normalización incorrecta")
	}
	for _, s := range []string{"", "02-aa-bb-cc-dd-ee", "invalid", "02:aa:bb:cc:dd:ee:zz"} {
		if _, err := peerPath(s); err == nil {
			t.Fatal("identidad inválida aceptada")
		}
	}
}
func TestPasskeyShape(t *testing.T) {
	if n, e := parsePasskey("000042"); e != nil || n != 42 {
		t.Fatal("no acepta ceros iniciales")
	}
	for _, s := range []string{"", "12345", "1234567", "+12345", "１２３４５６", " 12345"} {
		if _, e := parsePasskey(s); e == nil {
			t.Fatal("entrada inválida aceptada")
		}
	}
}
