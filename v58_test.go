package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"orbital-agent/internal/config"
	"orbital-agent/internal/security"
)

// manual brain selector — Orbital default, Muse selectable
// with prompt, other AI only when connected; selection persists.
func TestV58BrainSelector(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a, h := testApp(t)
	cookie, csrf := login(t, a, h)
	post := func(path, body string) map[string]any {
		req := httptest.NewRequest("POST", "http://127.0.0.1:47891"+path, strings.NewReader(body))
		req.Host = "127.0.0.1:47891"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Orbital-CSRF", csrf)
		req.AddCookie(&http.Cookie{Name: security.CookieName, Value: cookie})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Header().Get("Content-Length") == "" {
			t.Fatal("writeJSON must set Content-Length (tunnel IncompleteRead fix)")
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s: %v body %s", path, err, rec.Body.String())
		}
		return out
	}

	// Default Orbital, OpenRouter disabled (not connected).
	sel := a.brainSelector()
	if sel["selection"] != "orbital" {
		t.Fatalf("default selection %v", sel["selection"])
	}
	for _, o := range sel["options"].([]brainOption) {
		if o.ID == "openrouter" && o.Selectable {
			t.Fatal("unconnected OpenRouter must not be selectable")
		}
		if o.ID == "muse" && (!o.Selectable || o.Status != "not_connected") {
			t.Fatalf("muse option %+v", o)
		}
	}
	// Unconnected provider select refused, selection unchanged.
	out := post("/api/brain/select", `{"brain":"openrouter"}`)
	if out["ok"] != false || a.ai.Selection() != "orbital" {
		t.Fatalf("unconnected select: %v sel=%s", out, a.ai.Selection())
	}
	// Muse selectable even before connect; chat queues, local brain
	// does not execute it.
	out = post("/api/brain/select", `{"brain":"muse"}`)
	if out["ok"] != true || a.ai.Selection() != "muse" {
		t.Fatalf("muse select: %v", out)
	}
	if got := a.store.Get().BrainSelection; got != "muse" {
		t.Fatalf("persisted BrainSelection %q", got)
	}
	markMuseConnectedForTest(a)
	out = post("/api/chat", `{"text":"notepad kholo"}`)
	if out["engine"] != "muse-bridge" || a.museQueueLen() != 1 {
		t.Fatalf("muse chat queue: %v q=%d", out, a.museQueueLen())
	}
	if cmd := a.nextMuseCommand(); !strings.HasPrefix(cmd, "notepad kholo") || a.museQueueLen() != 1 { // picked, not deleted until reply
		t.Fatalf("next command %q", cmd)
	}
	// Connected provider becomes selectable + routes provider chat.
	_, _ = a.store.Update(func(c *config.Config) {
		pc := c.AIProviders["openrouter"]
		pc.Connected = true
		pc.Model = "openrouter/auto"
		c.AIProviders["openrouter"] = pc
	})
	out = post("/api/brain/select", `{"brain":"openrouter"}`)
	if out["ok"] != true || a.ai.Selection() != "openrouter" {
		t.Fatalf("openrouter select: %v", out)
	}
	// Back to Orbital default.
	out = post("/api/brain/select", `{"brain":"orbital"}`)
	if out["ok"] != true || a.ai.Selection() != "orbital" {
		t.Fatalf("orbital select: %v", out)
	}
	// Muse status: waiting vs connected by recent MCP call.
	a.bridgeEndpointFn = nil
	a.museLastCall.Store(time.Now().UnixNano())
	if _, connected := a.museBridgeState(); connected {
		t.Fatal("tunnel not ready: must not claim Muse connected")
	}
}
