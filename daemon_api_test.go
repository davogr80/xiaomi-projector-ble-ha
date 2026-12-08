package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type fakeControl struct {
	status      daemonStatus
	result      keyResult
	err         *apiError
	lastKey     string
	calls       int
	quiet       int
	quietCalls  int
	pinErr      *apiError
	lastPin     string
	pinCalls    int
	startErr    *apiError
	startCalls  int
	startMethod string
	startWindow time.Duration
}

func (f *fakeControl) Status() daemonStatus { return f.status }

func (f *fakeControl) QuietFor(seconds int) int {
	f.quietCalls++
	f.quiet = seconds
	return seconds
}

func (f *fakeControl) SendKey(name string) (keyResult, *apiError) {
	f.calls++
	f.lastKey = name
	if f.err != nil {
		return keyResult{}, f.err
	}
	return f.result, nil
}

func (f *fakeControl) SubmitPasskey(pin string) *apiError {
	f.pinCalls++
	f.lastPin = pin
	return f.pinErr
}

func (f *fakeControl) StartCommission(method string, window time.Duration) *apiError {
	f.startCalls++
	f.startMethod = method
	f.startWindow = window
	return f.startErr
}

func do(t *testing.T, h http.Handler, method, path, ctype, body string) (*http.Response, map[string]interface{}) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	resp := rec.Result()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]interface{}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &decoded); err != nil {
			t.Fatalf("respuesta no JSON (%d): %s", resp.StatusCode, data)
		}
	}
	return resp, decoded
}

func TestStateIsReadOnlyJSON(t *testing.T) {
	c := &fakeControl{status: daemonStatus{Bonded: true, Connected: true, Subscribed: true, Advertising: false, Generation: 3, KeysAccepted: 1, PowerAvailable: false}}
	h := newAPIHandler(c, "")
	resp, body := do(t, h, http.MethodGet, "/state", "", "")
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	if body["bonded"] != true || body["subscribed"] != true || body["power_available"] != false {
		t.Fatalf("body=%v", body)
	}
	if resp, _ := do(t, h, http.MethodPost, "/state", "application/json", `{}`); resp.StatusCode != 405 {
		t.Fatalf("POST /state status=%d", resp.StatusCode)
	}
	if resp, _ := do(t, h, http.MethodGet, "/key", "", ""); resp.StatusCode != 405 {
		t.Fatalf("GET /key status=%d", resp.StatusCode)
	}
}

func TestKeyHappyPath(t *testing.T) {
	c := &fakeControl{result: keyResult{Key: "right", Generation: 5, PressOK: true, ReleaseOK: true, HoldMS: 200}}
	h := newAPIHandler(c, "")
	resp, body := do(t, h, http.MethodPost, "/key", "application/json", `{"name":"right"}`)
	if resp.StatusCode != 200 || c.lastKey != "right" {
		t.Fatalf("status=%d body=%v last=%q", resp.StatusCode, body, c.lastKey)
	}
	result, _ := body["result"].(map[string]interface{})
	if result["key"] != "right" || result["generation"] != float64(5) {
		t.Fatalf("result=%v", result)
	}
}

func TestKeyRejections(t *testing.T) {
	cases := []struct {
		name    string
		ctype   string
		body    string
		status  int
		errCode string
		calls   int
	}{
		{"sin content-type", "", `{"name":"right"}`, 415, "unsupported_media_type", 0},
		{"tipo equivocado pero admitido", "text/plain", `{"name":"right"}`, 415, "unsupported_media_type", 0},
		{"power", "application/json", `{"name":"power"}`, 200, "", 1},
		{"clave desconocida", "application/json", `{"name":"back"}`, 400, "unknown_key", 0},
		{"campo extra", "application/json", `{"name":"right","hold_ms":9000}`, 400, "bad_json", 0},
		{"json roto", "application/json", `{"name":`, 400, "bad_json", 0},
		{"dos objetos", "application/json", `{"name":"right"}{"name":"left"}`, 400, "trailing_data", 0},
		{"sin nombre", "application/json", `{}`, 400, "missing_name", 0},
		{"nombre vacío", "application/json", `{"name":""}`, 400, "missing_name", 0},
		{"cuerpo grande", "application/json", `{"name":"` + strings.Repeat("a", maxRequestBody) + `"}`, 413, "request_too_large", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &fakeControl{}
			h := newAPIHandler(c, "")
			resp, body := do(t, h, http.MethodPost, "/key", tc.ctype, tc.body)
			if resp.StatusCode != tc.status {
				t.Fatalf("status=%d, quiero %d (body=%v)", resp.StatusCode, tc.status, body)
			}
			if (tc.errCode == "" && body["error"] != nil) || (tc.errCode != "" && body["error"] != tc.errCode) {
				t.Fatalf("error=%v, quiero %s", body["error"], tc.errCode)
			}
			if c.calls != tc.calls {
				t.Fatalf("llamadas=%d", c.calls)
			}
		})
	}
}

func TestKeyPropagatesGateErrors(t *testing.T) {
	cases := []struct {
		name   string
		err    *apiError
		status int
		code   string
	}{
		{"sin suscripción", notReady(blockNotSubscribed), 409, "not_ready"},
		{"sin vínculo", notReady(blockBondMissing), 409, "not_ready"},
		{"generación cambiada", linkChanged(blockGenerationChange), 503, "link_changed"},
		{"monitor caído", linkChanged(blockMonitorDown), 503, "link_changed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &fakeControl{err: tc.err}
			h := newAPIHandler(c, "")
			resp, body := do(t, h, http.MethodPost, "/key", "application/json", `{"name":"up"}`)
			if resp.StatusCode != tc.status || body["error"] != tc.code {
				t.Fatalf("status=%d body=%v", resp.StatusCode, body)
			}
			if body["reason"] == "" {
				t.Fatalf("falta reason: %v", body)
			}
		})
	}
}

func TestTokenIsOptionalButEnforced(t *testing.T) {
	c := &fakeControl{result: keyResult{Key: "up"}}
	h := newAPIHandler(c, "s3cr3t")
	req := httptest.NewRequest(http.MethodPost, "/key", strings.NewReader(`{"name":"up"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("sin token status=%d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/key", strings.NewReader(`{"name":"up"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Hogpd-Token", "s3cr3t")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("con token status=%d body=%s", rec.Code, rec.Body.String())
	}
	// /state stays readable on loopback so HA can poll without the token.
	if resp, _ := do(t, h, http.MethodGet, "/state", "", ""); resp.StatusCode != 200 {
		t.Fatalf("/state status=%d", resp.StatusCode)
	}
}

func TestQuietRoute(t *testing.T) {
	cases := []struct {
		name    string
		ctype   string
		body    string
		status  int
		errCode string
		seconds int
		calls   int
	}{
		{"ventana explícita", "application/json", `{"seconds":30}`, 200, "", 30, 1},
		{"vacío usa el valor por defecto", "application/json", `{}`, 200, "", defaultQuietSeconds, 1},
		{"cuerpo vacío usa el valor por defecto", "application/json", ``, 200, "", defaultQuietSeconds, 1},
		{"cero inválido", "application/json", `{"seconds":0}`, 400, "invalid_seconds", 0, 0},
		{"demasiado largo", "application/json", `{"seconds":601}`, 400, "invalid_seconds", 0, 0},
		{"campo extra", "application/json", `{"seconds":30,"force":true}`, 400, "bad_json", 0, 0},
		{"json roto", "application/json", `{"seconds":`, 400, "bad_json", 0, 0},
		{"dos objetos", "application/json", `{"seconds":30}{"seconds":60}`, 400, "trailing_data", 0, 0},
		{"sin content-type", "", `{"seconds":30}`, 415, "unsupported_media_type", 0, 0},
		{"cuerpo grande", "application/json", `{"seconds":` + strings.Repeat("1", maxRequestBody) + `}`, 413, "request_too_large", 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &fakeControl{}
			h := newAPIHandler(c, "")
			resp, body := do(t, h, http.MethodPost, "/quiet", tc.ctype, tc.body)
			if resp.StatusCode != tc.status {
				t.Fatalf("status=%d, quiero %d (body=%v)", resp.StatusCode, tc.status, body)
			}
			if tc.errCode != "" && body["error"] != tc.errCode {
				t.Fatalf("error=%v, quiero %s", body["error"], tc.errCode)
			}
			if c.quietCalls != tc.calls {
				t.Fatalf("llamadas=%d, quiero %d", c.quietCalls, tc.calls)
			}
			if tc.calls > 0 {
				if c.quiet != tc.seconds {
					t.Fatalf("seconds=%d, quiero %d", c.quiet, tc.seconds)
				}
				if body["quiet_seconds"] != float64(tc.seconds) || body["ok"] != true {
					t.Fatalf("body=%v", body)
				}
			}
		})
	}
	// Only POST, and the token rule is the same as /key.
	c := &fakeControl{}
	h := newAPIHandler(c, "s3cr3t")
	if resp, _ := do(t, h, http.MethodGet, "/quiet", "", ""); resp.StatusCode != 405 {
		t.Fatalf("GET status=%d", resp.StatusCode)
	}
	if resp, _ := do(t, h, http.MethodPost, "/quiet", "application/json", `{"seconds":30}`); resp.StatusCode != 401 {
		t.Fatalf("sin token status=%d", resp.StatusCode)
	}
	if c.quietCalls != 0 {
		t.Fatalf("sin token no debe aplicarse: %d", c.quietCalls)
	}
	req := httptest.NewRequest(http.MethodPost, "/quiet", strings.NewReader(`{"seconds":30}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Hogpd-Token", "s3cr3t")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("con token status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestCommissionPinRoute(t *testing.T) {
	cases := []struct {
		name    string
		ctype   string
		body    string
		status  int
		errCode string
		calls   int
		pin     string
	}{
		{"pin válido", "application/json", `{"pin":"123456"}`, 200, "", 1, "123456"},
		{"pin vacío", "application/json", `{"pin":""}`, 400, "missing_pin", 0, ""},
		{"campo extra", "application/json", `{"pin":"123456","force":true}`, 400, "bad_json", 0, ""},
		{"json roto", "application/json", `{"pin":`, 400, "bad_json", 0, ""},
		{"dos objetos", "application/json", `{"pin":"123456"}{"pin":"654321"}`, 400, "trailing_data", 0, ""},
		{"sin content-type", "", `{"pin":"123456"}`, 415, "unsupported_media_type", 0, ""},
		{"cuerpo grande", "application/json", `{"pin":"` + strings.Repeat("1", maxRequestBody) + `"}`, 413, "request_too_large", 0, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &fakeControl{}
			h := newAPIHandler(c, "")
			resp, body := do(t, h, http.MethodPost, "/commission/pin", tc.ctype, tc.body)
			if resp.StatusCode != tc.status {
				t.Fatalf("status=%d, quiero %d (body=%v)", resp.StatusCode, tc.status, body)
			}
			if tc.errCode != "" && body["error"] != tc.errCode {
				t.Fatalf("error=%v, quiero %s", body["error"], tc.errCode)
			}
			if c.pinCalls != tc.calls {
				t.Fatalf("llamadas=%d, quiero %d", c.pinCalls, tc.calls)
			}
			if tc.calls > 0 {
				if c.lastPin != tc.pin {
					t.Fatalf("pin=%q, quiero %q", c.lastPin, tc.pin)
				}
				if body["ok"] != true {
					t.Fatalf("body=%v", body)
				}
			}
		})
	}
	// Propaga el error del daemon (por ejemplo, ninguna ventana abierta) en
	// vez de inventarse un 200: la API no sabe mejor que el daemon si hay un
	// passkey pendiente.
	errC := &fakeControl{pinErr: &apiError{Status: 409, Code: "no_passkey_pending"}}
	h := newAPIHandler(errC, "")
	if resp, body := do(t, h, http.MethodPost, "/commission/pin", "application/json", `{"pin":"123456"}`); resp.StatusCode != 409 || body["error"] != "no_passkey_pending" {
		t.Fatalf("status=%d body=%v", resp.StatusCode, body)
	}
	// Solo POST, y la regla de token es la misma que /key y /quiet.
	c := &fakeControl{}
	h = newAPIHandler(c, "s3cr3t")
	if resp, _ := do(t, h, http.MethodGet, "/commission/pin", "", ""); resp.StatusCode != 405 {
		t.Fatalf("GET status=%d", resp.StatusCode)
	}
	if resp, _ := do(t, h, http.MethodPost, "/commission/pin", "application/json", `{"pin":"123456"}`); resp.StatusCode != 401 {
		t.Fatalf("sin token status=%d", resp.StatusCode)
	}
	if c.pinCalls != 0 {
		t.Fatalf("sin token no debe aplicarse: %d", c.pinCalls)
	}
	req := httptest.NewRequest(http.MethodPost, "/commission/pin", strings.NewReader(`{"pin":"123456"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Hogpd-Token", "s3cr3t")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("con token status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestUnknownRoute(t *testing.T) {
	h := newAPIHandler(&fakeControl{}, "")
	if resp, _ := do(t, h, http.MethodGet, "/power", "", ""); resp.StatusCode != 404 {
		t.Fatalf("status=%d", resp.StatusCode)
	}
}

func TestStateQuietWithdrawal(t *testing.T) {
	for _, tc := range []struct {
		name      string
		removeErr error
		want      string
	}{
		{name: "success", want: "confirmed"},
		{name: "failure", removeErr: errors.New("MGMT rejected removal"), want: "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newTestDaemon(t, &linkObserver{})
			h := newAPIHandler(d, "")
			check := func(want string, advertising bool) {
				t.Helper()
				resp, body := do(t, h, http.MethodGet, "/state", "", "")
				if resp.StatusCode != 200 || body["quiet_mgmt_withdrawal"] != want || body["advertising"] != advertising {
					t.Fatalf("status=%d body=%v, want withdrawal=%q advertising=%t", resp.StatusCode, body, want, advertising)
				}
			}
			d.withdrawAdvertising = func() error {
				check("pending", true)
				return tc.removeErr
			}
			check("inactive", false)
			do(t, h, http.MethodPost, "/quiet", "application/json", `{"seconds":90}`)
			d.setAdvertising(false)
			check("pending", false) // Local off with no MGMT request.
			d.advertising = true
			check("pending", true)
			d.setAdvertising(false)
			check(tc.want, false)
			do(t, h, http.MethodPost, "/quiet", "application/json", `{"seconds":90}`)
			d.setAdvertising(false)
			check(tc.want, false) // An extension and a no-op retain the result.
			d.quietUntil = time.Now().Add(-time.Second)
			check("inactive", false)
			d.QuietFor(90)
			check("pending", false) // A fresh window cannot reuse an old result.
		})
	}
}

func TestStateQuietWithdrawalSpanningWindows(t *testing.T) {
	d := newTestDaemon(t, &linkObserver{})
	d.QuietFor(90)
	d.advertising = true
	d.withdrawAdvertising = func() error {
		d.mu.Lock()
		d.quietUntil = time.Now().Add(-time.Second)
		d.mu.Unlock()
		d.QuietFor(90)
		return nil
	}
	d.setAdvertising(false)
	_, body := do(t, newAPIHandler(d, ""), http.MethodGet, "/state", "", "")
	if body["quiet_mgmt_withdrawal"] != "pending" {
		t.Fatalf("previous window's withdrawal leaked into the new window: %v", body)
	}
}
