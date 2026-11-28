package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeControl struct {
	status     daemonStatus
	result     keyResult
	err        *apiError
	lastKey    string
	calls      int
	quiet      int
	quietCalls int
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
		{"power", "application/json", `{"name":"power"}`, 403, "power_disabled", 0},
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
			if body["error"] != tc.errCode {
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

func TestUnknownRoute(t *testing.T) {
	h := newAPIHandler(&fakeControl{}, "")
	if resp, _ := do(t, h, http.MethodGet, "/power", "", ""); resp.StatusCode != 404 {
		t.Fatalf("status=%d", resp.StatusCode)
	}
}
