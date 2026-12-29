package aiconnect

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"orbital-agent/internal/config"
)

// v4.7: OpenRouter chat request construction (mock) + auto-active.
func TestV47OpenRouterChatMock(t *testing.T) {
	m, creds := testManager(t)
	var gotPath, gotAuth string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &gotBody)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"I am Orbital, powered by OpenRouter."}}]}`))
	}))
	defer srv.Close()
	// Simulate OAuth-connected OpenRouter pointing at mock.
	_ = creds.Set("ai:openrouter", "sk-or-test")
	_, _ = m.Store.Update(func(c *config.Config) {
		if c.AIProviders == nil {
			c.AIProviders = map[string]config.AIProviderConfig{}
		}
		c.AIProviders["openrouter"] = config.AIProviderConfig{
			BaseURL: srv.URL + "/api/v1", Model: "openrouter/auto", Connected: true}
	})
	m.markConnected("openrouter", "oauth")
	// v7.0 B4: connecting never overrides selection; user selects.
	if m.Selection() != "orbital" {
		t.Fatalf("connect must not auto-activate, selection %q", m.Selection())
	}
	if err := m.SetActive("openrouter"); err != nil {
		t.Fatal(err)
	}
	_, _ = m.Store.Update(func(c *config.Config) { c.Language = "bn" })
	res := m.Chat("sys", "who are you?")
	if !res.Attempted || !strings.Contains(res.Reply, "OpenRouter") {
		t.Fatalf("chat result %+v", res)
	}
	if gotPath != "/api/v1/chat/completions" || gotAuth != "Bearer sk-or-test" {
		t.Fatalf("request %s auth=%q", gotPath, gotAuth)
	}
	if gotBody["model"] != "openrouter/auto" {
		t.Fatalf("model %v", gotBody["model"])
	}
	msgs, _ := gotBody["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("messages %v", gotBody["messages"])
	}
	// Test button = real ping showing reply.
	ok, msg := m.TestConnection("openrouter")
	if !ok || !strings.Contains(msg, "উত্তর দিয়েছে") {
		t.Fatalf("test ping %v %q", ok, msg)
	}
}

// v4.7: credits failure surfaces Bangla, attempted=true.
func TestV47CreditsErrorBangla(t *testing.T) {
	m, creds := testManager(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(402)
		_, _ = w.Write([]byte(`{"error":{"message":"insufficient credits"}}`))
	}))
	defer srv.Close()
	_ = creds.Set("ai:openrouter", "sk-or-test")
	_, _ = m.Store.Update(func(c *config.Config) {
		if c.AIProviders == nil {
			c.AIProviders = map[string]config.AIProviderConfig{}
		}
		c.AIProviders["openrouter"] = config.AIProviderConfig{
			BaseURL: srv.URL + "/api/v1", Model: "openrouter/auto", Connected: true}
		c.AIActiveProvider = "openrouter"
		c.BrainSelection = "openrouter"
		c.Language = "bn"
	})
	res := m.Chat("sys", "hello")
	if !res.Attempted || !strings.Contains(res.ErrBN, "ক্রেডিট") {
		t.Fatalf("402 must be Bangla credits error: %+v", res)
	}
	if ok, msg := m.TestConnection("openrouter"); ok || !strings.Contains(msg, "ক্রেডিট") {
		t.Fatalf("test 402: %v %q", ok, msg)
	}
}

// v4.7: no provider selected -> not attempted (local fallback silent).
func TestV47NoProviderNotAttempted(t *testing.T) {
	m, _ := testManager(t)
	if res := m.Chat("sys", "hi"); res.Attempted {
		t.Fatalf("orbital core must not attempt remote: %+v", res)
	}
}
