package aiconnect

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"orbital-agent/internal/config"
	"orbital-agent/internal/credstore"
)

func testManager(t *testing.T) (*Manager, credstore.Store) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	store := config.NewStoreAt(t.TempDir())
	creds := credstore.NewMemory()
	return New(store, creds), creds
}

func TestPKCE(t *testing.T) {
	verifier, challenge := NewPKCE()
	if len(verifier) < 43 {
		t.Fatalf("verifier too short: %d", len(verifier))
	}
	sum := sha256.Sum256([]byte(verifier))
	if challenge != base64.RawURLEncoding.EncodeToString(sum[:]) {
		t.Fatal("challenge must be S256(verifier)")
	}
}

func TestProviderValidation(t *testing.T) {
	m, creds := testManager(t)
	if err := m.Save("openai-compatible", "http://evil.example/v1", "m", "k", "", "", ""); err == nil {
		t.Fatal("plain http non-loopback must be rejected")
	}
	if err := m.Save("openai-compatible", "https://api.example.com/v1", "", "k", "", "", ""); err == nil {
		t.Fatal("model required")
	}
	if err := m.Save("openai", "https://api.openai.com/v1", "gpt-4o-mini", "sk-test-secret", "", "", ""); err != nil {
		t.Fatal(err)
	}
	// Secret in credstore only, never in config/status.
	if v, ok := creds.Get("ai:openai"); !ok || v != "sk-test-secret" {
		t.Fatal("key must be in credstore")
	}
	data, _ := json.Marshal(m.Statuses())
	if strings.Contains(string(data), "sk-test-secret") {
		t.Fatal("status must never echo key")
	}
	cfgData, _ := json.Marshal(m.Store.Get())
	if strings.Contains(string(cfgData), "sk-test-secret") {
		t.Fatal("config must never contain key")
	}
	found := false
	for _, st := range m.Statuses() {
		if st.ID == "openai" && st.KeySaved {
			found = true
		}
	}
	if !found {
		t.Fatal("keySaved indicator missing")
	}
	// Disconnect deletes secret.
	if err := m.Disconnect("openai"); err != nil {
		t.Fatal(err)
	}
	if creds.Has("ai:openai") {
		t.Fatal("disconnect must delete secret")
	}
}

func TestTestConnectionFakeServer(t *testing.T) {
	m, _ := testManager(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer good-key" {
			w.WriteHeader(401)
			return
		}
		if r.URL.Path != "/v1/chat/completions" {
			w.WriteHeader(404)
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"OK"}}]}`))
	}))
	defer srv.Close()
	if err := m.Save("openai-compatible", srv.URL+"/v1", "m1", "bad", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if ok, _ := m.TestConnection("openai-compatible"); ok {
		t.Fatal("bad key must fail test")
	}
	if err := m.Save("openai-compatible", srv.URL+"/v1", "m1", "good-key", "", "", ""); err != nil {
		t.Fatal(err)
	}
	ok, msg := m.TestConnection("openai-compatible")
	if !ok || msg == "" {
		t.Fatalf("good key must pass: %v %q", ok, msg)
	}
}

func TestOpenRouterExchangeFake(t *testing.T) {
	m, creds := testManager(t)
	var gotBody map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &gotBody)
		_, _ = w.Write([]byte(`{"key":"sk-or-issued"}`))
	}))
	defer srv.Close()
	m.OpenRouterKeysURL = srv.URL
	if err := m.exchange("openrouter", config.AIProviderConfig{}, "code123", "verifier123", "http://127.0.0.1:1/callback"); err != nil {
		t.Fatal(err)
	}
	if gotBody["code"] != "code123" || gotBody["code_verifier"] != "verifier123" || gotBody["code_challenge_method"] != "S256" {
		t.Fatalf("exchange body %v", gotBody)
	}
	if secret, ok := m.secret("openrouter"); !ok || secret != "sk-or-issued" {
		t.Fatal("issued key must be stored")
	}
	_ = creds
}

func TestOAuthCallbackStateMismatchAndSuccess(t *testing.T) {
	m, _ := testManager(t)
	// Fake HF token endpoint.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"access_token":"hf-token","refresh_token":"hf-refresh","expires_in":3600}`))
	}))
	defer srv.Close()
	m.HFTokenURL = srv.URL
	if err := m.Save("huggingface", "", "", "", "client-123", "", ""); err != nil {
		t.Fatal(err)
	}
	var authURL string
	m.OpenBrowser = func(u string) { authURL = u }
	if err := m.StartOAuth("huggingface"); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" ||
		!strings.Contains(q.Get("scope"), "inference-api") {
		t.Fatalf("authorize params %v", q)
	}
	redirect := q.Get("redirect_uri")
	// State mismatch is ignored (a forged loopback request must not
	// kill a real login) and must not store a token.
	resp, err := http.Get(redirect + "?code=abc&state=WRONG")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	time.Sleep(50 * time.Millisecond)
	for _, st := range m.Statuses() {
		if st.ID == "huggingface" && st.OAuthState != "waiting" {
			t.Fatalf("state mismatch must be ignored, got %q", st.OAuthState)
		}
	}
	if m.Creds.Has("ai:huggingface") {
		t.Fatal("no token may be stored on state mismatch")
	}
	// Correct state on the same flow still succeeds.
	resp, err = http.Get(redirect + "?code=abc&state=" + q.Get("state"))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if secret, ok := m.secret("huggingface"); ok && secret == "hf-token" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("token exchange did not store token")
}

func TestHFGoogleNeedClientFields(t *testing.T) {
	m, _ := testManager(t)
	if err := m.StartOAuth("huggingface"); err == nil {
		t.Fatal("HF without client_id must explain setup, not fake login")
	}
	if err := m.StartOAuth("gemini"); err == nil {
		t.Fatal("Gemini without client/project must explain setup")
	}
	if err := m.StartOAuth("openai"); err == nil {
		t.Fatal("OpenAI has no account login")
	}
	if err := m.StartOAuth("anthropic"); err == nil {
		t.Fatal("Anthropic has no account login")
	}
	_ = os.Getenv
}
