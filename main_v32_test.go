package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"orbital-agent/internal/system"
)

// v3.2 contract regressions: the Connect blink bug was backend
// {connect:{state}} vs JS data.state. Both shapes must now be present.
func TestConnectContractFlattened(t *testing.T) {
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
	out := post("/api/connect/start", `{"consentDownload":false}`)
	// No cloudflared in test env (finder may find none): either
	// needs_download or connecting, but BOTH shapes must agree.
	if out["state"] == nil || out["sizeMb"] == nil {
		t.Fatalf("flattened state/sizeMb missing: %v", out)
	}
	conn, _ := out["connect"].(map[string]any)
	if conn == nil || conn["state"] != out["state"] {
		t.Fatalf("nested connect must match flattened: %v", out)
	}
	if out["state"] == "needs_download" && out["needsDownload"] != true {
		t.Fatalf("needsDownload flag missing: %v", out)
	}
	// MuseEnabled must NOT be true before ready.
	if a.store.Get().MuseEnabled && out["state"] != "ready" {
		t.Fatal("MuseEnabled only on ready")
	}
	post("/api/connect/disconnect", `{}`)

	// Voice download shape flattened.
	out = post("/api/voice/download", `{"model":"base","consent":false}`)
	if out["voice"] == nil || out["download"] == nil {
		t.Fatalf("voice flattened shape missing: %v", out)
	}
	// v4.2: Safe Mode toggle applies immediately, no Allow card.
	out = post("/api/config", `{"safeMode":false}`)
	if out["needsApproval"] == true {
		t.Fatalf("safe mode toggle must not need approval: %v", out)
	}
	cfg, _ := out["config"].(map[string]any)
	if cfg == nil || cfg["safeMode"] != false {
		t.Fatalf("config must echo safeMode=false: %v", out)
	}
	out = post("/api/config", `{"safeMode":true}`)
	cfg, _ = out["config"].(map[string]any)
	if cfg == nil || cfg["safeMode"] != true {
		t.Fatalf("safe mode must turn back on: %v", out)
	}
	// AI providers: no secret echo.
	out = post("/api/ai/save", `{"provider":"openai","baseUrl":"https://api.openai.com/v1","model":"gpt-4o-mini","apiKey":"sk-never-echo"}`)
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), "sk-never-echo") {
		t.Fatal("AI save must never echo key")
	}
	// Brain direct-update status shape (v5.5, no manual add).
	req := httptest.NewRequest("GET", "http://127.0.0.1:47891/api/brains", nil)
	req.Host = "127.0.0.1:47891"
	req.AddCookie(&http.Cookie{Name: "orbital_session", Value: cookie})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "brainUpdate") {
		t.Fatalf("brains endpoint %d %s", rec.Code, rec.Body.String())
	}
}

func TestStopLatch(t *testing.T) {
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
	defer a.resume()
	post("/api/stop", `{}`)
	if !system.IsStopped() {
		t.Fatal("stop must latch")
	}
	for _, tc := range []struct{ path, body string }{
		{"/api/chat", `{"text":"open notepad"}`},
		{"/api/control/type", `{"text":"hi"}`},
		{"/api/connect/start", `{"consentDownload":false}`},
		{"/api/voice/transcribe", `{"audioBase64":""}`},
		// v4.3: /api/update/* exempt from stopped latch (recovery path;
		// approval callback still refuses install while stopped).
	} {
		out := post(tc.path, tc.body)
		if out["stopped"] != true {
			t.Fatalf("%s must refuse while stopped: %v", tc.path, out)
		}
		if !system.IsStopped() {
			t.Fatalf("%s must not implicitly resume", tc.path)
		}
	}
	out := post("/api/resume", `{}`)
	if out["ok"] != true || system.IsStopped() {
		t.Fatal("explicit resume must clear latch")
	}
}
