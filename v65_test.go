package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"orbital-agent/internal/config"
	"orbital-agent/internal/security"
)

// v6.5: Muse brain selected -> chat queues for orbital_next_command,
// local brain must NOT execute or silently fall back; unreachable
// (bridge not ready / Muse not picked up) is said plainly.
func TestV65MuseQueueNoLocalFallback(t *testing.T) {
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
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s: %v body %s", path, err, rec.Body.String())
		}
		return out
	}
	if out := post("/api/brain/select", `{"brain":"muse"}`); out["ok"] != true {
		t.Fatalf("select muse: %v", out)
	}
	for _, text := range []string{"open private window in browser", "open browser"} {
		out := post("/api/chat", `{"text":"`+text+`"}`)
		if out["engine"] != "muse-bridge" {
			t.Fatalf("chat %q engine=%v, local brain must not run it: %v", text, out["engine"], out)
		}
		reply, _ := out["reply"].(string)
		if strings.Contains(reply, "defaultapps") || strings.Contains(reply, "Opened") {
			t.Fatalf("chat %q reply %q must not claim local execution", text, reply)
		}
		if !strings.Contains(reply, "not connected") && !strings.Contains(reply, "not picked it up") {
			t.Fatalf("chat %q reply %q must plainly say Muse unreachable", text, reply)
		}
	}
	if a.museQueueLen() != 2 {
		t.Fatalf("queue len %d want 2", a.museQueueLen())
	}
	if cmd := a.nextMuseCommand(); !strings.HasPrefix(cmd, "open private window in browser") {
		t.Fatalf("next command %q", cmd)
	}
	// Selection normalization: "Muse" persisted value still queues.
	_, _ = a.store.Update(func(c *config.Config) { c.BrainSelection = " Muse " })
	if a.ai.Selection() != "muse" {
		t.Fatalf("normalized selection %q", a.ai.Selection())
	}
	out := post("/api/chat", `{"text":"open browser"}`)
	if out["engine"] != "muse-bridge" {
		t.Fatalf("normalized muse chat engine=%v", out["engine"])
	}
}
