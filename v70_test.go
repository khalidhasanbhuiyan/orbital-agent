package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"orbital-agent/internal/aiconnect"
	"orbital-agent/internal/config"
	"orbital-agent/internal/credstore"
	"orbital-agent/internal/muse"
	"orbital-agent/internal/relay"
	"orbital-agent/internal/security"
)

func v70Post(t *testing.T, h http.Handler, cookie, csrf, path, body string) map[string]any {
	t.Helper()
	req := httptest.NewRequest("POST", "http://127.0.0.1:47891"+path, strings.NewReader(body))
	req.Host = "127.0.0.1:47891"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Orbital-CSRF", csrf)
	req.AddCookie(&http.Cookie{Name: security.CookieName, Value: cookie})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s: %v %s", path, err, rec.Body.String())
	}
	return out
}

// B2: brain package version gate is numeric semver, not string
// compare ("10.0.0" < "3.0.0" lexicographically).
func TestV70BrainVersionSemver(t *testing.T) {
	for v, tooOld := range map[string]bool{
		"": false, "3.0.0": false, "3.0": false, "10.0.0": false,
		"v10.2.1": false, "2.9.9": true, "2.10.0": true, "0.9": true,
	} {
		if got := brainVersionTooOld(v); got != tooOld {
			t.Errorf("brainVersionTooOld(%q) = %v, want %v", v, got, tooOld)
		}
	}
}

// B1: relay-only bridge is reflected in museBridgeState/selector,
// re-clicking Connect while ready is a no-op (no token rotation),
// disconnect resets MuseEnabled and rotates the pairing token.
func TestV70RelayBridgeStateAndReconnect(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ORBITAL_RELAY_URL", "")
	relaySrv := httptest.NewServer(relay.NewServer().Handler())
	defer relaySrv.Close()

	a, h := testApp(t)
	a.mcpSrv = &muse.Server{Store: a.store, Approvals: a.approvals,
		Token: a.museToken, OnCall: func(string) { a.museLastCall.Store(time.Now().UnixNano()) }}
	_, _ = a.store.Update(func(c *config.Config) { c.RelayURL = relaySrv.URL })
	cookie, csrf := login(t, a, h)

	out := v70Post(t, h, cookie, csrf, "/api/connect/start", `{}`)
	if out["ok"] != true {
		t.Fatalf("connect start: %v", out)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if st, _ := a.museBridgeState(); st == "waiting" || st == "connected" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	st, connected := a.museBridgeState()
	if st != "waiting" && st != "connected" {
		t.Fatalf("relay ready but museBridgeState=%q connected=%v connect=%v",
			st, connected, a.connectStatus())
	}
	if !a.store.Get().MuseEnabled {
		t.Fatal("relay ready must enable Muse bridge")
	}
	// Ready relay alone is not Muse connected.
	sel := a.brainSelector()
	for _, o := range sel["options"].([]brainOption) {
		if o.ID == "muse" && o.Connected && o.Status != "connected" {
			t.Fatalf("selector connected/status mismatch: %+v", o)
		}
	}
	// Re-click Connect while ready: no-op, token unchanged.
	// Verification may still be in flight (state connecting/
	// verifying is honest then); poll to ready instead of
	// demanding it instantly.
	tok := a.museToken()
	out = v70Post(t, h, cookie, csrf, "/api/connect/start", `{}`)
	if out["ok"] != true {
		t.Fatalf("reconnect while ready: %v", out)
	}
	deadline = time.Now().Add(15 * time.Second)
	for out["state"] != "ready" && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		out = a.connectStatus()
	}
	if out["state"] != "ready" {
		t.Fatalf("reconnect never ready: %v", out)
	}
	if a.museToken() != tok {
		t.Fatal("re-click Connect rotated pairing token, breaking pairing")
	}
	// Disconnect resets.
	out = v70Post(t, h, cookie, csrf, "/api/connect/disconnect", `{}`)
	if out["ok"] != true {
		t.Fatalf("disconnect: %v", out)
	}
	if a.store.Get().MuseEnabled {
		t.Fatal("disconnect must reset MuseEnabled=false")
	}
	if a.museToken() == tok {
		t.Fatal("real disconnect must rotate pairing token")
	}
	if st, connected := a.museBridgeState(); connected || st == "waiting" {
		t.Fatalf("after disconnect state=%q connected=%v", st, connected)
	}
}

// B4: /api/ai/active and /api/brain/select validate identically.
func TestV70ActiveAndSelectConsistent(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a, h := testApp(t)
	cookie, csrf := login(t, a, h)
	for _, id := range []string{"openrouter", "ollama", "mcp", "unknown"} {
		out := v70Post(t, h, cookie, csrf, "/api/ai/active", `{"provider":"`+id+`"}`)
		if out["ok"] == true {
			t.Errorf("/api/ai/active %q succeeded unconnected", id)
		}
		out = v70Post(t, h, cookie, csrf, "/api/brain/select", `{"brain":"`+id+`"}`)
		if out["ok"] == true {
			t.Errorf("/api/brain/select %q succeeded unconnected", id)
		}
		if a.ai.Selection() != "orbital" {
			t.Fatalf("selection changed by rejected %q -> %q", id, a.ai.Selection())
		}
	}
	// Normalized ids work on both routes for orbital/muse.
	out := v70Post(t, h, cookie, csrf, "/api/ai/active", `{"provider":" Muse "}`)
	if out["ok"] != true || a.ai.Selection() != "muse" {
		t.Fatalf("ai/active muse: %v sel=%q", out, a.ai.Selection())
	}
	out = v70Post(t, h, cookie, csrf, "/api/brain/select", `{"brain":" Orbital "}`)
	if out["ok"] != true || a.ai.Selection() != "orbital" {
		t.Fatalf("brain/select orbital: %v sel=%q", out, a.ai.Selection())
	}
}

// B3: provider-brain failure reply respects UI language.
func TestV70ProviderBrainErrorLanguage(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(402)
		_, _ = w.Write([]byte(`{"error":{"message":"insufficient credits"}}`))
	}))
	defer srv.Close()
	a, _ := testApp(t)
	creds := credstore.NewMemory()
	_ = creds.Set("ai:openrouter", "sk-or-test")
	a.ai = aiconnect.New(a.store, creds)
	_, _ = a.store.Update(func(c *config.Config) {
		c.AIProviders["openrouter"] = config.AIProviderConfig{
			BaseURL: srv.URL + "/api/v1", Model: "openrouter/auto", Connected: true}
		c.BrainSelection = "openrouter"
		c.AIActiveProvider = "openrouter"
		c.Language = "en"
	})
	r := a.providerBrainReply(context.Background(), "hello", a.store.Get(), false)
	if strings.Contains(r.Reply, "ক্রেডিট") || !strings.Contains(r.Reply, "credit") {
		t.Fatalf("EN provider error must be English: %q", r.Reply)
	}
	_, _ = a.store.Update(func(c *config.Config) { c.Language = "bn" })
	r = a.providerBrainReply(context.Background(), "hello", a.store.Get(), false)
	if !strings.Contains(r.Reply, "ক্রেডিট") {
		t.Fatalf("BN provider error must be Bangla: %q", r.Reply)
	}
}

// R1/R6 provider side: a provider plan must not execute steps for
// negated or question commands, even if it returns them.
func TestV70ProviderPlanGuarded(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		content := `{"reply":"Closing chrome.","steps":[{"action":"close_app","target":"chrome","label":"Close chrome"}]}`
		out, _ := json.Marshal(map[string]any{"choices": []any{
			map[string]any{"message": map[string]any{"content": content}}}})
		_, _ = w.Write(out)
	}))
	defer srv.Close()
	a, _ := testApp(t)
	creds := credstore.NewMemory()
	_ = creds.Set("ai:openrouter", "sk-or-test")
	a.ai = aiconnect.New(a.store, creds)
	_, _ = a.store.Update(func(c *config.Config) {
		c.AIProviders["openrouter"] = config.AIProviderConfig{
			BaseURL: srv.URL + "/api/v1", Model: "openrouter/auto", Connected: true}
		c.BrainSelection = "openrouter"
		c.AIActiveProvider = "openrouter"
	})
	for _, q := range []string{"don't close chrome", "how do I close chrome?",
		"can you explain how to close chrome?"} {
		r := a.providerBrainReply(context.Background(), q, a.store.Get(), false)
		if len(r.Steps) > 0 {
			t.Errorf("providerBrainReply(%q) steps %+v, want none", q, r.Steps)
		}
	}
}
