package main

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

const (
	maxRequestBody          = 512
	defaultCommissionWindow = 300 * time.Second
	// Igual que commission_window: int(1,60) minutos en config.yaml.
	maxCommissionWindow = 3600 * time.Second
)

// newAPIHandler builds the restricted local API. There is no CORS, no proxy
// headers, no method override and no Power route. Every mutating request must
// be a single JSON object whose only field is "name".
func newAPIHandler(ctrl daemonControl, token string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/state", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeAPIError(w, &apiError{Status: 405, Code: "method_not_allowed"})
			return
		}
		writeJSON(w, http.StatusOK, ctrl.Status())
	})
	mux.HandleFunc("/key", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeAPIError(w, &apiError{Status: 405, Code: "method_not_allowed"})
			return
		}
		if !hasJSONContentType(r.Header.Get("Content-Type")) {
			writeAPIError(w, &apiError{Status: 415, Code: "unsupported_media_type"})
			return
		}
		if token != "" && r.Header.Get("X-Hogpd-Token") != token {
			writeAPIError(w, &apiError{Status: 401, Code: "unauthorized"})
			return
		}
		name, err := decodeKeyRequest(r.Body)
		if err != nil {
			writeAPIError(w, err)
			return
		}
		res, apiErr := ctrl.SendKey(name)
		if apiErr != nil {
			writeAPIError(w, apiErr)
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "result": res})
	})
	mux.HandleFunc("/quiet", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeAPIError(w, &apiError{Status: 405, Code: "method_not_allowed"})
			return
		}
		if !hasJSONContentType(r.Header.Get("Content-Type")) {
			writeAPIError(w, &apiError{Status: 415, Code: "unsupported_media_type"})
			return
		}
		if token != "" && r.Header.Get("X-Hogpd-Token") != token {
			writeAPIError(w, &apiError{Status: 401, Code: "unauthorized"})
			return
		}
		seconds, err := decodeQuietRequest(r.Body)
		if err != nil {
			writeAPIError(w, err)
			return
		}
		left := ctrl.QuietFor(seconds)
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "quiet_seconds": left})
	})
	mux.HandleFunc("/commission/pin", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeAPIError(w, &apiError{Status: 405, Code: "method_not_allowed"})
			return
		}
		if !hasJSONContentType(r.Header.Get("Content-Type")) {
			writeAPIError(w, &apiError{Status: 415, Code: "unsupported_media_type"})
			return
		}
		if token != "" && r.Header.Get("X-Hogpd-Token") != token {
			writeAPIError(w, &apiError{Status: 401, Code: "unauthorized"})
			return
		}
		pin, err := decodePinRequest(r.Body)
		if err != nil {
			writeAPIError(w, err)
			return
		}
		if apiErr := ctrl.SubmitPasskey(pin); apiErr != nil {
			writeAPIError(w, apiErr)
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
	})
	mux.HandleFunc("/commission/start", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeAPIError(w, &apiError{Status: 405, Code: "method_not_allowed"})
			return
		}
		if !hasJSONContentType(r.Header.Get("Content-Type")) {
			writeAPIError(w, &apiError{Status: 415, Code: "unsupported_media_type"})
			return
		}
		if token != "" && r.Header.Get("X-Hogpd-Token") != token {
			writeAPIError(w, &apiError{Status: 401, Code: "unauthorized"})
			return
		}
		method, window, err := decodeCommissionStartRequest(r.Body)
		if err != nil {
			writeAPIError(w, err)
			return
		}
		if apiErr := ctrl.StartCommission(method, window); apiErr != nil {
			writeAPIError(w, apiErr)
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeAPIError(w, &apiError{Status: 404, Code: "not_found"})
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}

func hasJSONContentType(v string) bool {
	media, _, _ := strings.Cut(v, ";")
	return strings.EqualFold(strings.TrimSpace(media), "application/json")
}

func decodeKeyRequest(body io.Reader) (string, *apiError) {
	limited := io.LimitReader(body, maxRequestBody+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return "", &apiError{Status: 400, Code: "bad_request"}
	}
	if len(data) > maxRequestBody {
		return "", &apiError{Status: 413, Code: "request_too_large"}
	}
	var req struct {
		Name string `json:"name"`
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return "", &apiError{Status: 400, Code: "bad_json"}
	}
	var extra interface{}
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return "", &apiError{Status: 400, Code: "trailing_data"}
	}
	if req.Name == "" {
		return "", &apiError{Status: 400, Code: "missing_name"}
	}
	if powerRequested(req.Name) {
		return "", &apiError{Status: 403, Code: "power_disabled", Reason: "power is out of scope until a physical arrow is verified"}
	}
	if _, ok := lookupKey(req.Name); !ok {
		return "", &apiError{Status: 400, Code: "unknown_key"}
	}
	return req.Name, nil
}

// decodePinRequest accepts exactly {"pin":"123456"}: six ASCII digits, no
// trimming or repair, same contract as parsePasskeyDigits.
func decodePinRequest(body io.Reader) (string, *apiError) {
	limited := io.LimitReader(body, maxRequestBody+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return "", &apiError{Status: 400, Code: "bad_request"}
	}
	if len(data) > maxRequestBody {
		return "", &apiError{Status: 413, Code: "request_too_large"}
	}
	var req struct {
		Pin string `json:"pin"`
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return "", &apiError{Status: 400, Code: "bad_json"}
	}
	var extra interface{}
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return "", &apiError{Status: 400, Code: "trailing_data"}
	}
	if req.Pin == "" {
		return "", &apiError{Status: 400, Code: "missing_pin"}
	}
	return req.Pin, nil
}

// decodeCommissionStartRequest accepts exactly
// {"pairing_method":"passkey"|"justworks"|"adb"} with an optional
// {"window_seconds":N}. The default matches the startup commission window
// (5 min) and the maximum matches config.yaml's 60-minute schema limit.
func decodeCommissionStartRequest(body io.Reader) (string, time.Duration, *apiError) {
	limited := io.LimitReader(body, maxRequestBody+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return "", 0, &apiError{Status: 400, Code: "bad_request"}
	}
	if len(data) > maxRequestBody {
		return "", 0, &apiError{Status: 413, Code: "request_too_large"}
	}
	var req struct {
		PairingMethod string `json:"pairing_method"`
		WindowSeconds *int   `json:"window_seconds"`
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return "", 0, &apiError{Status: 400, Code: "bad_json"}
	}
	var extra interface{}
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return "", 0, &apiError{Status: 400, Code: "trailing_data"}
	}
	if req.PairingMethod == "" {
		return "", 0, &apiError{Status: 400, Code: "missing_pairing_method"}
	}
	if _, err := pairingCapability(req.PairingMethod); err != nil {
		return "", 0, &apiError{Status: 400, Code: "invalid_pairing_method", Reason: adbSanitize(err.Error())}
	}
	window := defaultCommissionWindow
	if req.WindowSeconds != nil {
		// Validate the integer before converting: multiplying a huge int by
		// time.Second can overflow int64 and wrap into a negative duration.
		if *req.WindowSeconds < 1 || *req.WindowSeconds > int(maxCommissionWindow/time.Second) {
			return "", 0, &apiError{Status: 400, Code: "invalid_window_seconds"}
		}
		window = time.Duration(*req.WindowSeconds) * time.Second
	}
	return req.PairingMethod, window, nil
}

// decodeQuietRequest accepts an empty body (default window) or exactly
// {"seconds":N} with 1 <= N <= maxQuietSeconds. It never accepts negative or
// zero values silently: the caller must ask for a real window.
func decodeQuietRequest(body io.Reader) (int, *apiError) {
	limited := io.LimitReader(body, maxRequestBody+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return 0, &apiError{Status: 400, Code: "bad_request"}
	}
	if len(data) > maxRequestBody {
		return 0, &apiError{Status: 413, Code: "request_too_large"}
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return defaultQuietSeconds, nil
	}
	var req struct {
		Seconds *int `json:"seconds"`
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return 0, &apiError{Status: 400, Code: "bad_json"}
	}
	var extra interface{}
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return 0, &apiError{Status: 400, Code: "trailing_data"}
	}
	if req.Seconds == nil {
		return defaultQuietSeconds, nil
	}
	if *req.Seconds < 1 || *req.Seconds > maxQuietSeconds {
		return 0, &apiError{Status: 400, Code: "invalid_seconds"}
	}
	return *req.Seconds, nil
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeAPIError(w http.ResponseWriter, e *apiError) {
	body := map[string]interface{}{"ok": false, "error": e.Code}
	if e.Reason != "" {
		body["reason"] = e.Reason
	}
	writeJSON(w, e.Status, body)
}

// loopbackOnly reports whether addr binds exclusively to 127.0.0.0/8 or ::1.
// The daemon refuses anything else: the API is not authenticated at the
// transport level and must not be reachable from the LAN.
func loopbackOnly(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// apiServer applies finite timeouts so a stuck client cannot pin a goroutine.
func apiServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      5 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    8 << 10,
	}
}
