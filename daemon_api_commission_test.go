package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCommissionStartOpensAllThreeMethods(t *testing.T) {
	for _, method := range []string{pairingPasskey, pairingJustWorks, pairingADB} {
		t.Run(method, func(t *testing.T) {
			c := &fakeControl{}
			h := newAPIHandler(c, "")
			resp, body := do(t, h, http.MethodPost, "/commission/start", "application/json",
				fmt.Sprintf(`{"pairing_method":%q}`, method))
			if resp.StatusCode != 200 || body["ok"] != true {
				t.Fatalf("status=%d body=%v", resp.StatusCode, body)
			}
			if c.startCalls != 1 || c.startMethod != method || c.startWindow != 300*time.Second {
				t.Fatalf("start calls=%d method=%q window=%s", c.startCalls, c.startMethod, c.startWindow)
			}
		})
	}
}

func TestCommissionStartAcceptsExplicitWindowSeconds(t *testing.T) {
	c := &fakeControl{}
	h := newAPIHandler(c, "")
	resp, body := do(t, h, http.MethodPost, "/commission/start", "application/json",
		`{"pairing_method":"passkey","window_seconds":90}`)
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d body=%v", resp.StatusCode, body)
	}
	if c.startWindow != 90*time.Second {
		t.Fatalf("window=%s, want 90s", c.startWindow)
	}
}

func TestCommissionStartRejectsActiveWindowAndBadInput(t *testing.T) {
	for _, tc := range []struct {
		name     string
		body     string
		startErr *apiError
		status   int
		code     string
		calls    int
	}{
		{"ya_activa", `{"pairing_method":"passkey"}`, notReady("commissioning_active"), 409, "not_ready", 1},
		{"metodo_invalido", `{"pairing_method":"otro"}`, nil, 400, "invalid_pairing_method", 0},
		{"sin_metodo", `{}`, nil, 400, "missing_pairing_method", 0},
		{"campo_extra", `{"pairing_method":"adb","force":true}`, nil, 400, "bad_json", 0},
		{"segundo_menos", `{"pairing_method":"adb","window_seconds":0}`, nil, 400, "invalid_window_seconds", 0},
		{"mas_de_una_hora", `{"pairing_method":"adb","window_seconds":3601}`, nil, 400, "invalid_window_seconds", 0},
		{"overflow_segundos", `{"pairing_method":"adb","window_seconds":10000000000}`, nil, 400, "invalid_window_seconds", 0},
		{"max_int64_segundos", `{"pairing_method":"adb","window_seconds":9223372036854775807}`, nil, 400, "invalid_window_seconds", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &fakeControl{startErr: tc.startErr}
			h := newAPIHandler(c, "")
			resp, body := do(t, h, http.MethodPost, "/commission/start", "application/json", tc.body)
			if resp.StatusCode != tc.status || body["error"] != tc.code {
				t.Fatalf("status=%d body=%v, want %d/%s", resp.StatusCode, body, tc.status, tc.code)
			}
			if c.startCalls != tc.calls {
				t.Fatalf("start called %d times, want %d", c.startCalls, tc.calls)
			}
		})
	}
}

func TestCommissionStartKeepsTokenGate(t *testing.T) {
	c := &fakeControl{}
	h := newAPIHandler(c, "s3cr3t")
	body := `{"pairing_method":"passkey"}`

	req := httptest.NewRequest(http.MethodPost, "/commission/start", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 401 || c.startCalls != 0 {
		t.Fatalf("sin token status=%d calls=%d", rec.Code, c.startCalls)
	}

	req = httptest.NewRequest(http.MethodPost, "/commission/start", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Hogpd-Token", "s3cr3t")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || c.startCalls != 1 {
		t.Fatalf("con token status=%d calls=%d", rec.Code, c.startCalls)
	}
}
