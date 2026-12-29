package aiconnect

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"orbital-agent/internal/config"
	"orbital-agent/internal/credstore"
)

func TestV79Catalog(t *testing.T) {
	free := 0
	for _, m := range OpenRouterCatalog {
		if m.Free {
			free++
			if m.ID != "openrouter/free" && !strings.HasSuffix(m.ID, ":free") {
				t.Fatalf("free badge on non-free id %s", m.ID)
			}
		}
		if m.Note == "uncensored" && m.Free {
			t.Fatalf("uncensored %s claimed free but provider charges", m.ID)
		}
	}
	if free < 14 {
		t.Fatalf("free models %d want >=14", free)
	}
	for _, id := range []string{"openrouter/free", "google/gemma-4-31b-it:free",
		"cognitivecomputations/dolphin-mistral-24b-venice-edition", "thedrummer/cydonia-24b-v4.1"} {
		found := false
		for _, m := range OpenRouterCatalog {
			if m.ID == id {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing %s", id)
		}
	}
	if fb := openRouterFallbacks("google/gemma-4-31b-it:free"); len(fb) < 3 || fb[0] != "google/gemma-4-31b-it:free" {
		t.Fatalf("free fallback %v", fb)
	}
	if fb := openRouterFallbacks("cognitivecomputations/dolphin-mistral-24b-venice-edition"); fb != nil {
		t.Fatalf("uncensored must not silently fall back: %v", fb)
	}
}

func TestV79FreeChatFallbackPayload(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}))
	defer srv.Close()
	store := config.NewStoreAt(t.TempDir())
	creds := credstore.NewFile(t.TempDir())
	_ = creds.Set("ai:openrouter", "sk-or-test")
	m := New(store, creds)
	_, _ = store.Update(func(c *config.Config) {
		if c.AIProviders == nil {
			c.AIProviders = map[string]config.AIProviderConfig{}
		}
		c.AIProviders["openrouter"] = config.AIProviderConfig{BaseURL: srv.URL + "/api/v1",
			Model: "z-ai/glm-5.3:free", Connected: true}
		c.BrainSelection = "openrouter"
	})
	res := m.ChatFor("openrouter", "sys", "hi")
	if res.Reply != "ok" {
		t.Fatalf("reply %+v", res)
	}
	models, _ := body["models"].([]any)
	if len(models) < 3 || models[0] != "z-ai/glm-5.3:free" {
		t.Fatalf("models fallback payload %v", body["models"])
	}
}

func TestV79PickerContract(t *testing.T) {
	app, _ := os.ReadFile("../web/static/app.js")
	i18n, _ := os.ReadFile("../web/static/i18n.js")
	for _, want := range []string{"modelCatalog", "model_unrestricted", "isUnrestrictedModel", "model_free"} {
		if !strings.Contains(string(app), want) && !strings.Contains(string(i18n), want) {
			t.Fatalf("picker missing %s", want)
		}
	}
	if !strings.Contains(string(i18n), "আনরেস্ট্রিক্টেড") || !strings.Contains(string(i18n), "Unrestricted") {
		t.Fatal("unrestricted badge EN/BN missing")
	}
}
