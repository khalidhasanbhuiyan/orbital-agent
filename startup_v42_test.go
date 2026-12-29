package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"orbital-agent/internal/config"
	"orbital-agent/internal/security"
	"orbital-agent/internal/system"
)

// v4.2: Safe Mode toggle applies immediately and persists across reload.
func TestV42SafeModeTogglePersist(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a, h := testApp(t)
	cookie, csrf := login(t, a, h)
	post := func(body string) map[string]any {
		req := httptest.NewRequest("POST", "http://127.0.0.1:47891/api/config", strings.NewReader(body))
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
	for _, want := range []bool{false, true, false} {
		out := post(`{"safeMode":` + map[bool]string{true: "true", false: "false"}[want] + `}`)
		if out["needsApproval"] == true {
			t.Fatalf("toggle must never need Allow: %v", out)
		}
		cfg, _ := out["config"].(map[string]any)
		if cfg == nil || cfg["safeMode"] != want {
			t.Fatalf("echo safeMode=%v want %v: %v", cfg["safeMode"], want, out)
		}
		if got := config.NewStoreAt(a.store.Dir()).Get().SafeMode; got != want {
			t.Fatalf("persisted safeMode=%v want %v (reload)", got, want)
		}
	}
}

// v4.2: ordinary click/type/open/hotkey never asks Allow, Safe Mode
// on or off; risky still asks in both.
func TestV42OrdinaryNoApprovalRiskyStillAsks(t *testing.T) {
	ordinary := [][2]string{
		{"click", ""}, {"click", "OK"}, {"type", "hello"}, {"open", "notepad"},
		{"open", "https://example.com"}, {"hotkey", "ctrl+c"}, {"hotkey", "enter"},
		{"hotkey", "alt+tab"}, {"media", "vol_up"},
	}
	for _, c := range ordinary {
		tier, _ := security.Classify(c[0], c[1])
		for _, safe := range []bool{true, false} {
			if security.NeedsApproval(tier, safe) {
				t.Errorf("%v tier%d safe=%v must not ask Allow", c, tier, safe)
			}
		}
	}
	risky := [][2]string{
		{"click", "Delete"}, {"click", "Pay now"}, {"type", "4111 1111 1111 1111"},
		{"type", "password=hunter2"}, {"open", "powershell"}, {"open", "evil.exe"},
		{"shell", "dir"}, {"lock", ""}, {"hotkey", "win+r"}, {"hotkey", "shift+delete"},
	}
	for _, c := range risky {
		tier, _ := security.Classify(c[0], c[1])
		for _, safe := range []bool{true, false} {
			if !security.NeedsApproval(tier, safe) {
				t.Errorf("%v tier%d safe=%v must ask Allow", c, tier, safe)
			}
		}
	}
	// Tier 2 extra: asks only with Safe Mode on.
	for _, c := range [][2]string{{"window", "close"}, {"hotkey", "alt+f4"}} {
		tier, _ := security.Classify(c[0], c[1])
		if tier != 2 || !security.NeedsApproval(tier, true) || security.NeedsApproval(tier, false) {
			t.Errorf("%v tier%d must ask only safe-on", c, tier)
		}
	}
}

// Executor dispatch mock: ordinary click endpoint runs through the
// injected executor with no Allow; approved risky action also dispatches.
func TestV42ExecutorDispatchMock(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a, h := testApp(t)
	var got []string
	a.executor = func(action, target string, run func() system.ActionResult) system.ActionResult {
		got = append(got, action)
		return system.ActionResult{OK: true, Action: action, Message: "Done mock", MessageBN: "হয়ে গেছে"}
	}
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
	out := post("/api/control/click", `{"x":10,"y":10}`)
	if out["ok"] != true || out["needsApproval"] == true || len(got) != 1 || got[0] != "click" {
		t.Fatalf("ordinary click must dispatch no-Allow: %v got=%v", out, got)
	}
	out = post("/api/control/type", `{"text":"password=hunter2"}`)
	if out["needsApproval"] != true {
		t.Fatalf("risky type must ask: %v", out)
	}
	id, _ := out["approvalId"].(string)
	out = post("/api/approve", `{"approvalId":"`+id+`","approve":true}`)
	if out["ok"] != true || len(got) != 2 || got[1] != "type" {
		t.Fatalf("approved action must dispatch: %v got=%v", out, got)
	}
	// Expired/unknown approval is not "Denied by user".
	out = post("/api/approve", `{"approvalId":"nope","approve":true}`)
	if out["ok"] == true || out["messageBn"] == nil || out["messageBn"] == "" {
		t.Fatalf("unknown approval must explain in Bangla: %v", out)
	}
}
