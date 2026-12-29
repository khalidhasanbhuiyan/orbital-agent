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

// v7.2: OpenRouter refusal surfaces as provider restriction (no
// partial), specific model picker persists + is used, Safe Mode
// ON/OFF persists and gates adult search, chat+voice.
func TestV72ProviderRefusalModelPickerSafeMode(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var lastModel atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(body, &req)
		if m, ok := req["model"].(string); ok {
			lastModel.Store(m)
		}
		content := `{"reply":"I can't help with that.","steps":[{"action":"open","target":"browser-private","label":"Open private window"}]}`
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
	get := func(path string) map[string]any {
		req := httptest.NewRequest("GET", "http://127.0.0.1:47891"+path, nil)
		req.Host = "127.0.0.1:47891"
		req.AddCookie(&http.Cookie{Name: security.CookieName, Value: cookie})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s: %v %s", path, err, rec.Body.String())
		}
		return out
	}

	// Model picker: options include auto + specific models.
	provs := get("/api/ai/providers")["providers"].([]any)
	var orOpts []any
	for _, pv := range provs {
		if pm, _ := pv.(map[string]any); pm["id"] == "openrouter" {
			orOpts, _ = pm["modelOptions"].([]any)
		}
	}
	if len(orOpts) < 14 || orOpts[0] != "openrouter/free" { // v7.9 free-first catalog
		t.Fatalf("openrouter modelOptions: %v", orOpts)
	}
	// Pick a specific model: persists across restart.
	post("/api/ai/save", `{"provider":"openrouter","baseUrl":"`+srv.URL+`/api/v1","model":"anthropic/claude-sonnet-4.5"}`)
	if got := config.NewStoreAt(a.store.Dir()).Get().AIProviders["openrouter"].Model; got != "anthropic/claude-sonnet-4.5" {
		t.Fatalf("picked model persisted %q", got)
	}

	// v7.23.3: model change voids Connected; test re-connects,
	// then select (the UI picker does save->test->select).
	if out := post("/api/ai/test", `{"provider":"openrouter"}`); out["ok"] != true {
		t.Fatalf("test after model pick: %v", out)
	}
	// Provider refusal: honest provider-restriction message, no steps.
	post("/api/brain/select", `{"brain":"openrouter"}`)
	out := post("/api/chat", `{"text":"open private window and search adult videos"}`)
	reply, _ := out["reply"].(string)
	if !strings.Contains(reply, "provider/model's restriction") ||
		!strings.Contains(reply, "Pick a different model") ||
		!strings.Contains(reply, "Orbital brain") {
		t.Fatalf("refusal must surface provider restriction + options: %q", reply)
	}
	if steps, _ := out["steps"].([]any); len(steps) != 0 {
		t.Fatalf("refusal must not partially execute: %v", out)
	}
	if lastModel.Load() != "anthropic/claude-sonnet-4.5" {
		t.Fatalf("chat must use picked model, used %v", lastModel.Load())
	}

	// Safe Mode persistence + adult search ON vs OFF (Orbital brain).
	post("/api/brain/select", `{"brain":"orbital"}`)
	post("/api/config", `{"safeMode":true}`)
	if !config.NewStoreAt(a.store.Dir()).Get().SafeMode {
		t.Fatal("safeMode ON must persist")
	}
	out = post("/api/chat", `{"text":"search adult videos","voice":true}`)
	if out["needsApproval"] != true {
		t.Fatalf("Safe ON adult search (voice) must ask Allow: %v", out)
	}
	post("/api/config", `{"safeMode":false}`)
	if config.NewStoreAt(a.store.Dir()).Get().SafeMode {
		t.Fatal("safeMode OFF must persist")
	}
	out = post("/api/chat", `{"text":"search adult videos","voice":true}`)
	if out["needsApproval"] == true {
		t.Fatalf("Safe OFF adult search must not ask Allow: %v", out)
	}
	steps, _ := out["steps"].([]any)
	if len(steps) != 1 {
		t.Fatalf("Safe OFF adult search steps: %v", out)
	}
	if st, _ := steps[0].(map[string]any); st["status"] != "done" ||
		!strings.Contains(st["target"].(string), "q=adult+videos") {
		t.Fatalf("Safe OFF adult search must execute full search: %v", st)
	}
}
