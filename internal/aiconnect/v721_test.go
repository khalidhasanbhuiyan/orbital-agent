package aiconnect

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"orbital-agent/internal/config"
)

func setupProvider(t *testing.T, provider, model, base string) *Manager {
	t.Helper()
	m, creds := testManager(t)
	_ = creds.Set("ai:"+provider, "sk-test-key")
	_, _ = m.Store.Update(func(c *config.Config) {
		if c.AIProviders == nil {
			c.AIProviders = map[string]config.AIProviderConfig{}
		}
		c.AIProviders[provider] = config.AIProviderConfig{BaseURL: base, Model: model, Connected: true}
		c.BrainSelection = provider
		c.AIActiveProvider = provider
	})
	return m
}

// Distinct typed errors: 401 != 403, 402 credit, 400 with safe body.
func TestV721TypedErrors(t *testing.T) {
	cases := map[int]string{401: "auth", 403: "forbidden", 402: "credit", 404: "model", 429: "rate_limit", 500: "server", 400: "bad_request"}
	for status, code := range cases {
		pe := ClassifyProviderError("openrouter", "OpenRouter", "test", status,
			errors.New("status 400: model is retired sk-secret123456"))
		if pe.Code != code || pe.ID == "" || !strings.HasPrefix(pe.ID, "OR-") {
			t.Fatalf("status %d -> %+v", status, pe)
		}
		if strings.Contains(pe.Detail+pe.EN+pe.BN, "sk-secret") {
			t.Fatalf("secret leaked: %+v", pe)
		}
	}
	if pe := ClassifyProviderError("openrouter", "OpenRouter", "chat", 0,
		errors.New("dial tcp: lookup openrouter.ai: no such host")); pe.Code != "network" && pe.Code != "dns" {
		t.Fatalf("network classify %+v", pe)
	}
}

// No auto-retry on 401/402; one limited retry on 429.
func TestV721RetryRules(t *testing.T) {
	old := chatRetryBackoff
	chatRetryBackoff = time.Millisecond
	defer func() { chatRetryBackoff = old }()
	for _, status := range []int{401, 402, 403, 400, 404} {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"message":"nope"}}`))
		}))
		m := setupProvider(t, "openrouter", "openrouter/free", srv.URL+"/api/v1")
		res := m.Chat("sys", "hi")
		srv.Close()
		if calls.Load() != 1 || res.ErrorID == "" || res.Attempted != true {
			t.Fatalf("status %d calls=%d res=%+v", status, calls.Load(), res)
		}
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429)
			_, _ = w.Write([]byte(`{"error":{"message":"slow down"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"model":"z-ai/glm-5.3:free","choices":[{"message":{"content":"OK"}}]}`))
	}))
	defer srv.Close()
	m := setupProvider(t, "openrouter", "openrouter/free", srv.URL+"/api/v1")
	res := m.Chat("sys", "hi")
	if calls.Load() != 2 || res.Reply != "OK" {
		t.Fatalf("429 retry calls=%d res=%+v", calls.Load(), res)
	}
	// Auto routing reveals the model that actually answered.
	if res.Model != "z-ai/glm-5.3:free" {
		t.Fatalf("actual model not revealed: %+v", res)
	}
}

// Safin Mac OpenRouter 400: Test sends smallest text ping (single
// model, max_tokens 64, one user message, no models array/tools),
// and the safe 400 body reaches the user message.
func TestV721OpenRouterTestPing400(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &gotBody)
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"error":{"message":"model xyz is not a valid model ID","code":400}}`))
	}))
	defer srv.Close()
	m := setupProvider(t, "openrouter", "openrouter/auto", srv.URL+"/api/v1")
	ok, msg := m.TestConnection("openrouter")
	if ok {
		t.Fatal("400 test must fail")
	}
	if !strings.Contains(msg, "400") || !strings.Contains(msg, "not a valid model") || !strings.Contains(msg, "[OR-400-") {
		t.Fatalf("400 message must show safe body + error ID: %q", msg)
	}
	if _, hasModels := gotBody["models"]; hasModels {
		t.Fatalf("test ping must not send fallback models array: %v", gotBody)
	}
	if _, hasTools := gotBody["tools"]; hasTools {
		t.Fatal("test ping must not send tools")
	}
	if gotBody["max_tokens"] != float64(64) {
		t.Fatalf("test ping max_tokens %v", gotBody["max_tokens"])
	}
	msgs, _ := gotBody["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("test ping messages %v", gotBody["messages"])
	}
}

// Gemini catalog + legacy migration.
func TestV721GeminiCatalog(t *testing.T) {
	p, _ := providerByID("gemini")
	if p.DefaultModel != "gemini-helium" || len(p.ModelCatalog) < 6 {
		t.Fatalf("gemini provider %+v", p)
	}
	for in, want := range map[string]string{
		"gemini-2.0-flash": "gemini-helium", "gemini-4-argon": "gemini-4-carbon",
		"gemini-3.7-flash": "gemini-3.8-flash", "gemini-2.5-pro": "gemini-3.8-flash",
		"gemini-2.5-flash": "gemini-3.5-flash-lite", "gemini-helium": "gemini-helium",
	} {
		if got := MigrateGeminiModel(in); got != want {
			t.Fatalf("migrate %s -> %s want %s", in, got, want)
		}
	}
	for _, m := range GeminiCatalog {
		if m.Unavailable == "" && m.ID == "" {
			t.Fatalf("selectable model without verified ID: %+v", m)
		}
	}
}

// Sanitize: no key/token/URL/username path in diagnostics.
func TestV721Sanitize(t *testing.T) {
	out := SanitizeDetail("key sk-abcdefgh12345678 at https://x.example/y C:\\Users\\safin\\file /Users/safin/x Bearer abcdef")
	for _, bad := range []string{"sk-abcdefgh", "x.example", "safin", "Bearer abcdef"} {
		if strings.Contains(out, bad) {
			t.Fatalf("sanitize leaked %q in %q", bad, out)
		}
	}
	if cleanPastedKey("  “sk-abc” ") != "sk-abc" {
		t.Fatal("smart-quote key trim failed")
	}
}
