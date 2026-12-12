package main

import "testing"

func TestHIDProfileContentIsFixed(t *testing.T) {
	nodes := hidProfileNodes(false)
	want := []struct{ path, kind, uuid string }{
		{"/hogpd/hid", kindService, "1812"},
		{"/hogpd/hid/map", kindCharacteristic, "2a4b"},
		{"/hogpd/hid/info", kindCharacteristic, "2a4a"},
		{"/hogpd/hid/report", kindCharacteristic, "2a4d"},
		{"/hogpd/hid/report/ref", kindDescriptor, "2908"},
		{"/hogpd/dis", kindService, "180a"},
		{"/hogpd/dis/pnp", kindCharacteristic, "2a50"},
	}
	if len(nodes) != len(want) {
		t.Fatalf("nodos=%d, quiero %d", len(nodes), len(want))
	}
	for i, w := range want {
		if nodes[i].Path != w.path || nodes[i].Kind != w.kind || nodes[i].UUID != w.uuid {
			t.Errorf("nodo %d = %+v, quiero %s/%s/%s", i, nodes[i], w.path, w.kind, w.uuid)
		}
	}
}

func TestHIDProfileExtraIsOptIn(t *testing.T) {
	base := hidProfileNodes(false)
	extra := hidProfileNodes(true)
	if len(extra) != len(base)+2 {
		t.Fatalf("extra nodes=%d, base=%d", len(extra), len(base))
	}
	has := func(nodes []gattNode, uuid string) bool {
		for _, n := range nodes {
			if n.UUID == uuid {
				return true
			}
		}
		return false
	}
	if has(base, "2a4c") || has(base, "2a4e") {
		t.Error("el perfil verificado no debe incluir 2A4C/2A4E por defecto")
	}
	if !has(extra, "2a4c") || !has(extra, "2a4e") {
		t.Error("el perfil extra debe incluir 2A4C y 2A4E")
	}
	for _, n := range extra {
		if n.UUID == "2a4c" {
			if len(n.Flags) != 1 || n.Flags[0] != "write-without-response" {
				t.Errorf("flags 2A4C=%v", n.Flags)
			}
		}
		if n.UUID == "2a4e" {
			if len(n.Flags) != 2 || n.Flags[0] != "read" || n.Flags[1] != "write-without-response" {
				t.Errorf("flags 2A4E=%v", n.Flags)
			}
		}
	}
}

func TestReportMapMatchesVerifiedBytes(t *testing.T) {
	v := reportMapValue()
	if len(v) != 147 {
		t.Fatalf("longitud del report map=%d", len(v))
	}
	if v[0] != 0x05 || v[1] != 0x01 || v[2] != 0x09 || v[10] != 0x19 || v[11] != 0xe0 {
		t.Fatalf("cabecera del report map inesperada: % x", v[:12])
	}
	// Two report IDs are declared (1 and 0xF1); only ID 1 has a Report
	// characteristic. The mismatch is documented, not silently changed.
	ids := 0
	for i := 0; i+1 < len(v); i++ {
		if v[i] == 0x85 {
			ids++
		}
	}
	if ids != 2 {
		t.Fatalf("report IDs declarados=%d, quiero 2", ids)
	}
	v2 := reportMapValue()
	v2[0] = 0xff
	if verifiedReportMap[0] == 0xff {
		t.Fatal("reportMapValue devolvió el slice interno")
	}
}

func TestLayoutFingerprintIgnoresMapOrder(t *testing.T) {
	a := map[string]uint16{"/hogpd/hid": 0x20, "/hogpd/hid/report": 0x22, "/hogpd/hid/report/ref": 0x23}
	b := map[string]uint16{}
	b["/hogpd/hid/report/ref"] = 0x23
	b["/hogpd/hid"] = 0x20
	b["/hogpd/hid/report"] = 0x22
	if layoutFingerprint(a) != layoutFingerprint(b) {
		t.Fatal("la huella depende del orden de inserción")
	}
	c := map[string]uint16{"/hogpd/hid": 0x20, "/hogpd/hid/report": 0x30, "/hogpd/hid/report/ref": 0x23}
	if layoutFingerprint(a) == layoutFingerprint(c) {
		t.Fatal("un handle distinto no cambió la huella")
	}
	if len(layoutFingerprint(a)) != 16 {
		t.Fatalf("huella=%q", layoutFingerprint(a))
	}
}

func TestNodeByPath(t *testing.T) {
	nodes := hidProfileNodes(true)
	if n, ok := nodeByPath(nodes, "/hogpd/hid/protocol"); !ok || n.UUID != "2a4e" {
		t.Fatalf("nodeByPath=%+v ok=%v", n, ok)
	}
	if _, ok := nodeByPath(nodes, "/hogpd/nope"); ok {
		t.Fatal("nodeByPath encontró un nodo inexistente")
	}
}

func TestWithBatteryAddsOnlyBAS(t *testing.T) {
	base := hidProfileNodes(false)
	got := withBattery(base)
	if len(got) != len(base)+2 {
		t.Fatalf("nodes=%d", len(got))
	}
	if got[len(got)-1].UUID != "2a19" || got[len(got)-2].UUID != "180f" {
		t.Fatal("battery nodes missing")
	}
}
