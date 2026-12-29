package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"orbital-agent/internal/brain"
	"orbital-agent/internal/config"
	"orbital-agent/internal/security"
	"orbital-agent/internal/system"
	"orbital-agent/internal/tunnel"
	"orbital-agent/internal/whisper"
)

func testApp(t *testing.T) (*app, http.Handler) {
	t.Helper()
	system.SetStopped(false) // global latch isolation between tests
	dir := t.TempDir()
	a := &app{
		store: config.NewStoreAt(dir), eng: brain.New(), sessions: security.NewSessions(),
		approvals: security.NewApprovals(), port: 47891, perfLabel: "balanced",
		whisper: whisper.New(dir), tunnel: tunnel.New(dir, 47891),
		museQueuePath: dir + "/muse-queue.json",
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/auth", a.handleAuth)
	a.routes(mux)
	return a, a.guard(mux)
}

func login(t *testing.T, a *app, h http.Handler) (cookie, csrf string) {
	t.Helper()
	code := a.sessions.NewLoginCode()
	req := httptest.NewRequest("GET", "http://127.0.0.1:47891/auth?code="+code, nil)
	req.Host = "127.0.0.1:47891"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("auth status %d", rec.Code)
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == security.CookieName {
			cookie = c.Value
			if !c.HttpOnly {
				t.Fatal("cookie must be HttpOnly")
			}
		}
	}
	if cookie == "" {
		t.Fatal("no session cookie")
	}
	// bootstrap for csrf
	req = httptest.NewRequest("GET", "http://127.0.0.1:47891/api/bootstrap", nil)
	req.Host = "127.0.0.1:47891"
	req.AddCookie(&http.Cookie{Name: security.CookieName, Value: cookie})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("bootstrap %d body %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "museToken") || strings.Contains(rec.Body.String(), "127.0.0.1") {
		t.Fatal("bootstrap must not leak token/localhost")
	}
	var boot map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &boot)
	csrf, _ = boot["csrf"].(string)
	if csrf == "" {
		t.Fatal("no csrf in bootstrap")
	}
	return cookie, csrf
}

func TestUnauthenticatedAndRebindingBlocked(t *testing.T) {
	_, h := testApp(t)
	for _, host := range []string{"127.0.0.1:47891", "127.0.0.1.attacker.example", "evil.example"} {
		req := httptest.NewRequest("GET", "http://"+host+"/api/bootstrap", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code == 200 {
			t.Fatalf("unauthenticated host %s must not succeed", host)
		}
	}
}

func TestCSRFAndApprovalFlow(t *testing.T) {
	a, h := testApp(t)
	cookie, csrf := login(t, a, h)

	post := func(path, body, csrfHeader string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "http://127.0.0.1:47891"+path, strings.NewReader(body))
		req.Host = "127.0.0.1:47891"
		req.Header.Set("Origin", "http://127.0.0.1:47891")
		if csrfHeader != "" {
			req.Header.Set("X-Orbital-CSRF", csrfHeader)
		}
		req.AddCookie(&http.Cookie{Name: security.CookieName, Value: cookie})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	if rec := post("/api/chat", `{"text":"hello"}`, ""); rec.Code != 403 {
		t.Fatalf("POST without CSRF must 403, got %d", rec.Code)
	}
	// Client 'confirmed' must not bypass Tier-3 approval.
	rec := post("/api/chat", `{"text":"run command dir","confirmed":true}`, csrf)
	var resp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["needsApproval"] != true || resp["approvalId"] == "" {
		t.Fatalf("shell chat must need approval: %s", rec.Body.String())
	}
	// GET state change rejected.
	req := httptest.NewRequest("GET", "http://127.0.0.1:47891/api/stop", nil)
	req.Host = "127.0.0.1:47891"
	req.AddCookie(&http.Cookie{Name: security.CookieName, Value: cookie})
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req)
	if rec2.Code != 405 {
		t.Fatalf("GET /api/stop must 405, got %d", rec2.Code)
	}
	// Connect copy before ready must refuse (never localhost).
	rec = post("/api/connect/copy", `{}`, csrf)
	if strings.Contains(rec.Body.String(), "127.0.0.1") || strings.Contains(rec.Body.String(), "copyText") {
		t.Fatalf("copy before ready must not return text: %s", rec.Body.String())
	}
	// Deny approval.
	id := resp["approvalId"].(string)
	rec = post("/api/approve", `{"approvalId":"`+id+`","approve":false}`, csrf)
	if rec.Code != 200 {
		t.Fatalf("deny approve %d", rec.Code)
	}
}

// v3.1 audit regressions at the HTTP layer: guide mode blocks control
// endpoints, malformed hotkeys need Tier-3 approval (and still cannot run),
// and stop bumps stopSeq so the web UI kills the mic.
func TestV31GuideHotkeyStopSeq(t *testing.T) {
	a, h := testApp(t)
	cookie, csrf := login(t, a, h)
	post := func(path, body string) map[string]any {
		req := httptest.NewRequest("POST", "http://127.0.0.1:47891"+path, strings.NewReader(body))
		req.Host = "127.0.0.1:47891"
		req.Header.Set("Origin", "http://127.0.0.1:47891")
		req.Header.Set("X-Orbital-CSRF", csrf)
		req.AddCookie(&http.Cookie{Name: security.CookieName, Value: cookie})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}
	// Guide on -> type/open/hotkey endpoints show only.
	post("/api/config", `{"guideMode":true}`)
	for _, tc := range []struct{ path, body string }{
		{"/api/control/type", `{"text":"hello"}`},
		{"/api/control/open", `{"target":"notepad"}`},
		{"/api/control/hotkey", `{"combo":"ctrl+c"}`},
	} {
		if out := post(tc.path, tc.body); out["guide"] != true {
			t.Fatalf("guide mode %s must not execute: %v", tc.path, out)
		}
	}
	if out := post("/api/chat", `{"text":"open notepad"}`); out["needsApproval"] == true {
		t.Fatalf("guide chat must not create approval: %v", out)
	}
	// Guide off -> malformed hotkey is Tier-3 approval, alias win+r too.
	post("/api/config", `{"guideMode":false}`)
	for _, combo := range []string{"win+foo+r", "meta+r", "shift+del"} {
		out := post("/api/control/hotkey", `{"combo":"`+combo+`"}`)
		if out["needsApproval"] != true || out["tier"] != float64(3) {
			t.Fatalf("hotkey %q must need tier-3 approval: %v", combo, out)
		}
	}
	// Stop bumps stopSeq visible via /api/ui/state.
	before := a.stopSeq.Load()
	post("/api/stop", `{}`)
	if a.stopSeq.Load() != before+1 {
		t.Fatal("stop must bump stopSeq for browser mic kill")
	}
	req := httptest.NewRequest("GET", "http://127.0.0.1:47891/api/ui/state", nil)
	req.Host = "127.0.0.1:47891"
	req.AddCookie(&http.Cookie{Name: security.CookieName, Value: cookie})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var st map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &st)
	if st["stopSeq"] != float64(a.stopSeq.Load()) || st["mode"] == "" {
		t.Fatalf("ui/state sync payload wrong: %v", st)
	}
}
