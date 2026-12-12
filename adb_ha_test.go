package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRunADBRelaysShellThroughHAWhenConfigured(t *testing.T) {
	var gotAuth, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		_, _ = w.Write([]byte(`{"service_response":{"media_player.x":{"adb_response":"<hierarchy/>"}}}`))
	}))
	defer srv.Close()
	prev := haADB
	haADB.entity, haADB.base, haADB.token = "media_player.x", srv.URL, "tok"
	t.Cleanup(func() { haADB = prev })

	out, err := runADB(context.Background(), 2*time.Second, "-s", "192.168.1.199:5555", "shell", "true")
	if err != nil || string(out) != "<hierarchy/>" {
		t.Fatalf("relay = (%q, %v)", out, err)
	}
	if gotAuth != "Bearer tok" || gotPath != "/services/androidtv/adb_command" {
		t.Fatalf("auth=%q path=%q", gotAuth, gotPath)
	}
}

func TestHARelayHTTPErrorIsRetryableOffline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer srv.Close()
	prev := haADB
	haADB.entity, haADB.base, haADB.token = "media_player.x", srv.URL, "tok"
	t.Cleanup(func() { haADB = prev })
	_, err := runADB(context.Background(), 2*time.Second, "-s", "t:1", "shell", "true")
	if !adbDeviceOffline(err) {
		t.Fatalf("err=%v", err)
	}
}

func TestConfigureHAADBValidates(t *testing.T) {
	prev := haADB
	t.Cleanup(func() { haADB = prev })
	if err := configureHAADB("light.x"); err == nil {
		t.Fatal("non media_player must fail")
	}
	t.Setenv("SUPERVISOR_TOKEN", "")
	t.Setenv("HASSIO_TOKEN", "")
	if err := configureHAADB("media_player.x"); err == nil {
		t.Fatal("missing token must fail")
	}
}
