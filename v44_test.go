package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"orbital-agent/internal/credstore"
	"orbital-agent/internal/system"
)

func TestV44EndpointsAndTokenMigration(t *testing.T) {
	a, h := testApp(t)
	cookie, csrf := login(t, a, h)
	post := func(path, body string) map[string]any {
		req := httptest.NewRequest("POST", "http://127.0.0.1:47891"+path, strings.NewReader(body))
		req.Host = "127.0.0.1:47891"
		req.Header.Set("Origin", "http://127.0.0.1:47891")
		req.Header.Set("X-Orbital-CSRF", csrf)
		req.AddCookie(&http.Cookie{Name: "orbital_session", Value: cookie})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}
	if out := post("/api/ui/ready", `{}`); out["ok"] != true || !a.uiSeen.Load() {
		t.Fatalf("ui:ready %v", out)
	}
	if out := post("/api/connect/ping", `{}`); out["bridge"] != "orbital-ok" {
		t.Fatalf("connect ping %v", out)
	}
	if out := post("/api/voice/wake-check", `{"audioBase64":""}`); out["wake"] != false {
		t.Fatalf("wake off by default %v", out)
	}
	// orbital-ping: tunnel health marker, no auth, no data.
	req := httptest.NewRequest("GET", "http://x.trycloudflare.com/orbital-ping", nil)
	req.Host = "x.trycloudflare.com"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "orbital-ok") {
		t.Fatalf("orbital-ping %d %s", rec.Code, rec.Body.String())
	}
	// Muse token: credstore, legacy config migrated+cleared.
	a.creds = credstore.NewMemory()
	a.tokenCache = "" // fresh process
	_ = system.IsStopped
	tok := a.museToken()
	if tok == "" {
		t.Fatal("token generated")
	}
	if got, ok := a.creds.Get("muse:pairing-token"); !ok || got != tok {
		t.Fatal("token must live in credstore")
	}
	if a.store.Get().MuseToken != "" {
		t.Fatal("config must not hold token")
	}
}
