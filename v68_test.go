package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"orbital-agent/internal/aiconnect"
	"orbital-agent/internal/config"
	"orbital-agent/internal/credstore"
	"orbital-agent/internal/security"
)

// live bug: OpenRouter selected but header showed Ready/Muse,
// "open browser" executed locally (-> defaultapps), "open camera"
// -> privacy-webcam, and a command was BOTH queued for Muse and
// executed locally. Selection must be exclusive and truthful:
// provider only / Muse queue only / Orbital local only, chat+voice.
func TestV68ExclusiveBrainSelection(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var providerHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		providerHits.Add(1)
		body, _ := io.ReadAll(r.Body)
		content := `{"reply":"OpenRouter answer: I can help.","steps":[]}`
		if strings.Contains(string(body), "open browser") {
			content = `{"reply":"Opening your browser.","steps":[{"action":"open","target":"browser","label":"Open browser"}]}`
		}
		out, _ := json.Marshal(map[string]any{"choices": []any{
			map[string]any{"message": map[string]any{"content": content}}}})
		_, _ = w.Write(out)
	}))
	defer srv.Close()

	a, h := testApp(t)
	creds := credstore.NewMemory()
	_ = creds.Set("ai:openrouter", "sk-or-test")
	a.ai = aiconnect.New(a.store, creds)
	cookie, csrf := login(t, a, h)
	// After login: mock base URL is loopback, bootstrap leak check
	// must stay meaningful for real configs.
	_, _ = a.store.Update(func(c *config.Config) {
		if c.AIProviders == nil {
			c.AIProviders = map[string]config.AIProviderConfig{}
		}
		c.AIProviders["openrouter"] = config.AIProviderConfig{
			BaseURL: srv.URL + "/api/v1", Model: "openrouter/auto", Connected: true}
	})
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
			t.Fatalf("%s: %v %s", path, err, rec.Body.String())
		}
		return out
	}
	stepsOf := func(out map[string]any) []any {
		s, _ := out["steps"].([]any)
		return s
	}

	// --- OpenRouter selected: provider only, chat + voice ---
	sel := post("/api/brain/select", `{"brain":"openrouter"}`)
	if sel["ok"] != true {
		t.Fatalf("select openrouter: %v", sel)
	}
	if bs, _ := sel["brainSelector"].(map[string]any); bs["selection"] != "openrouter" {
		t.Fatalf("selector must truthfully report openrouter: %v", bs)
	}
	// Persist across restart (fresh store, same config dir).
	if got := config.NewStoreAt(a.store.Dir()).Get().BrainSelection; got != "openrouter" {
		t.Fatalf("selection after restart %q want openrouter", got)
	}
	for _, voice := range []bool{false, true} {
		body := `{"text":"open browser"}`
		if voice {
			body = `{"text":"open browser","voice":true}`
		}
		before := providerHits.Load()
		out := post("/api/chat", body)
		if providerHits.Load() != before+1 {
			t.Fatalf("voice=%v provider must be asked exactly once", voice)
		}
		if out["provider"] != "OpenRouter" || out["pendingMuseId"] != nil {
			t.Fatalf("voice=%v provider-only reply: %v", voice, out)
		}
		st := stepsOf(out)
		if len(st) != 1 {
			t.Fatalf("voice=%v steps %v", voice, out)
		}
		step, _ := st[0].(map[string]any)
		if step["target"] != "browser" {
			t.Fatalf("voice=%v provider plan target %v, never defaultapps", voice, step)
		}
		if a.museQueueLen() != 0 {
			t.Fatal("provider command must never queue for Muse")
		}
	}
	out := post("/api/chat", `{"text":"what can you do?"}`)
	if out["provider"] != "OpenRouter" || len(stepsOf(out)) != 0 ||
		!strings.Contains(out["reply"].(string), "OpenRouter answer") {
		t.Fatalf("provider question: %v", out)
	}

	// Provider failure: plain error, NO local fallback execution.
	_, _ = a.store.Update(func(c *config.Config) {
		pc := c.AIProviders["openrouter"]
		pc.BaseURL = "http://127.0.0.1:1/api/v1"
		c.AIProviders["openrouter"] = pc
	})
	out = post("/api/chat", `{"text":"open browser"}`)
	if len(stepsOf(out)) != 0 || !strings.Contains(out["reply"].(string), "did not") {
		t.Fatalf("provider failure must not fall back locally: %v", out)
	}
	_, _ = a.store.Update(func(c *config.Config) {
		pc := c.AIProviders["openrouter"]
		pc.BaseURL = srv.URL + "/api/v1"
		c.AIProviders["openrouter"] = pc
	})

	// --- Muse selected: queue only, no provider, no local steps ---
	markMuseConnectedForTest(a)
	post("/api/brain/select", `{"brain":"muse"}`)
	before := providerHits.Load()
	out = post("/api/chat", `{"text":"open browser","voice":true}`)
	if providerHits.Load() != before || len(stepsOf(out)) != 0 ||
		out["pendingMuseId"] == "" || out["pendingMuseId"] == nil || a.museQueueLen() != 1 {
		t.Fatalf("muse queue only: %v pending=%d", out, a.museQueueLen())
	}

	// --- Orbital selected: local only, no provider, no queue ---
	post("/api/brain/select", `{"brain":"orbital"}`)
	if got := config.NewStoreAt(a.store.Dir()).Get().BrainSelection; got != "orbital" {
		t.Fatalf("orbital selection after restart %q", got)
	}
	before = providerHits.Load()
	out = post("/api/chat", `{"text":"open browser"}`)
	if providerHits.Load() != before {
		t.Fatal("orbital brain must never call a provider")
	}
	if a.museQueueLen() != 1 { // unchanged: nothing new queued
		t.Fatalf("orbital command queued for Muse: pending=%d", a.museQueueLen())
	}
	st := stepsOf(out)
	if len(st) == 0 {
		t.Fatalf("orbital local plan expected: %v", out)
	}
	if step, _ := st[0].(map[string]any); step["target"] != "browser" {
		t.Fatalf("orbital open browser target %v, never defaultapps", step)
	}
	out = post("/api/chat", `{"text":"what can you do?"}`)
	if providerHits.Load() != before || out["provider"] != nil && out["provider"] != "" {
		t.Fatalf("orbital question must stay local: %v", out)
	}
}
