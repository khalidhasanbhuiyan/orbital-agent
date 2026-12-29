package aiconnect

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"orbital-agent/internal/config"
)

// v7.0 B4: connecting/testing a provider never overrides an
// explicit brain selection (Orbital included); selection is manual.
func TestV70MarkConnectedNeverOverridesSelection(t *testing.T) {
	m, _ := testManager(t)
	if err := m.SetActive("orbital"); err != nil {
		t.Fatal(err)
	}
	m.markConnected("openrouter", "oauth")
	if m.Selection() != "orbital" {
		t.Fatalf("connect overrode explicit orbital -> %q", m.Selection())
	}
	if err := m.SetActive("muse"); err != nil {
		t.Fatal(err)
	}
	m.markConnected("openai", "api_key")
	if m.Selection() != "muse" {
		t.Fatalf("connect overrode muse -> %q", m.Selection())
	}
	// Explicitly selecting the now-connected provider works.
	if err := m.SetActive("openrouter"); err != nil {
		t.Fatal(err)
	}
	if m.Selection() != "openrouter" {
		t.Fatalf("selection %q", m.Selection())
	}
}

// v7.0 B4: one validation rule for every selection entry point:
// orbital/muse always; other brains only chat-capable + connected
// (ollama included); ids normalized.
func TestV70SetActiveValidationConsistent(t *testing.T) {
	m, _ := testManager(t)
	for _, id := range []string{"openrouter", "ollama", "mcp", "unknown", ""} {
		if err := m.SetActive(id); err == nil {
			t.Errorf("SetActive(%q) succeeded, want error", id)
		}
		if m.Selection() != "orbital" {
			t.Fatalf("failed SetActive(%q) changed selection to %q", id, m.Selection())
		}
	}
	m.markConnected("ollama", "none")
	if err := m.SetActive(" Ollama "); err != nil {
		t.Fatalf("connected ollama normalized select: %v", err)
	}
	if m.Selection() != "ollama" {
		t.Fatalf("selection %q", m.Selection())
	}
	if err := m.SetActive(" Muse "); err != nil || m.Selection() != "muse" {
		t.Fatalf("muse select err=%v sel=%q", err, m.Selection())
	}
}

// v7.0 B3: provider errors carry both languages; TestConnection
// respects the UI language instead of always Bangla.
func TestV70ProviderErrorLanguages(t *testing.T) {
	m, creds := testManager(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(402)
		_, _ = w.Write([]byte(`{"error":{"message":"insufficient credits"}}`))
	}))
	defer srv.Close()
	_ = creds.Set("ai:openrouter", "sk-or-test")
	_, _ = m.Store.Update(func(c *config.Config) {
		c.Language = "en"
		c.AIProviders["openrouter"] = config.AIProviderConfig{
			BaseURL: srv.URL + "/api/v1", Model: "openrouter/auto", Connected: true}
		c.BrainSelection = "openrouter"
		c.AIActiveProvider = "openrouter"
	})
	res := m.Chat("sys", "hello")
	if !res.Attempted || !strings.Contains(res.ErrEN, "credit") || strings.Contains(res.ErrEN, "ক্রেডিট") {
		t.Fatalf("ErrEN must be English: %+v", res)
	}
	if !strings.Contains(res.ErrBN, "ক্রেডিট") {
		t.Fatalf("ErrBN must be Bangla: %+v", res)
	}
	if ok, msg := m.TestConnection("openrouter"); ok ||
		!strings.Contains(msg, "credit") || strings.Contains(msg, "ক্রেডিট") {
		t.Fatalf("EN TestConnection must be English: %v %q", ok, msg)
	}
	_, _ = m.Store.Update(func(c *config.Config) { c.Language = "bn" })
	if ok, msg := m.TestConnection("openrouter"); ok || !strings.Contains(msg, "ক্রেডিট") {
		t.Fatalf("BN TestConnection must be Bangla: %v %q", ok, msg)
	}
	// Not-connected selected provider: both languages present.
	_, _ = m.Store.Update(func(c *config.Config) {
		pc := c.AIProviders["openrouter"]
		pc.Connected = false
		c.AIProviders["openrouter"] = pc
	})
	res = m.Chat("sys", "hello")
	if res.ErrEN == "" || res.ErrBN == "" {
		t.Fatalf("not-connected error needs both languages: %+v", res)
	}
}
