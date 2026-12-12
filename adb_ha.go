package main

// ADB through Home Assistant. The MiProjLAS2 adbd (Android 6.0.1) serves a
// single TCP session at a time, and HA's androidtv integration keeps that
// session permanently. Verified 2026-12-12: with the integration unloaded the
// projector answered CNXN with AUTH at once; with it loaded the native client
// timed out on every read ("device offline ... i/o timeout") and the PIN was
// never read. When --ha-adb-entity is set, shell commands are relayed through
// androidtv.adb_command (Supervisor proxy) instead of dialling a second
// session. No passkey is logged here; output is returned to the caller only.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
)

// haADB is configured once at start-up from --ha-adb-entity.
var haADB struct {
	entity string // media_player entity of the androidtv integration
	base   string // Supervisor proxy to HA Core API
	token  string
}

func configureHAADB(entity string) error {
	entity = strings.TrimSpace(entity)
	if entity == "" {
		return nil
	}
	if !strings.HasPrefix(entity, "media_player.") {
		return fmt.Errorf("ha-adb-entity debe ser una entidad media_player.*")
	}
	token := os.Getenv("SUPERVISOR_TOKEN")
	if token == "" {
		token = os.Getenv("HASSIO_TOKEN")
	}
	if token == "" {
		return fmt.Errorf("ha-adb-entity requiere SUPERVISOR_TOKEN (homeassistant_api: true)")
	}
	haADB.entity, haADB.token = entity, token
	haADB.base = "http://supervisor/core/api"
	return nil
}

// haADBShell runs one shell command through androidtv.adb_command and returns
// its stdout. Errors are phrased so adbDeviceOffline-style retries still work.
// haADBMu serializes relay calls: the projector's adbd accepts one session, so
// a blocking `am start -W` and a UIAutomator dump issued together make the HA
// relay time out (0.4.12, seen on the automatic re-pair after a reboot).
var haADBMu sync.Mutex

func haADBShell(ctx context.Context, shellCmd string) ([]byte, error) {
	haADBMu.Lock()
	defer haADBMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("adb: device offline (ha relay: %v)", err)
	}
	body, err := json.Marshal(map[string]string{"entity_id": haADB.entity, "command": shellCmd})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		haADB.base+"/services/androidtv/adb_command?return_response", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+haADB.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("adb: device offline (ha relay: %v)", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("adb: device offline (ha relay read: %v)", err)
	}
	defer clear(raw)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("adb: device offline (ha relay status %d)", resp.StatusCode)
	}
	var parsed struct {
		ServiceResponse map[string]struct {
			ADBResponse *string `json:"adb_response"`
		} `json:"service_response"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("adb: ha relay response invalid")
	}
	entry, ok := parsed.ServiceResponse[haADB.entity]
	if !ok || entry.ADBResponse == nil {
		// androidtv returns no adb_response when the command printed nothing.
		return nil, nil
	}
	return []byte(*entry.ADBResponse), nil
}
