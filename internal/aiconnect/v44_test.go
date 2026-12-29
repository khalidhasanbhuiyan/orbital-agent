package aiconnect

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSaveKeyDisconnectsAndSetActiveRestricts(t *testing.T) {
	m, _ := testManager(t)
	m.markConnected("openai", "api_key")
	if err := m.Save("openai", "https://api.openai.com/v1", "gpt-4o-mini", "sk-new", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if m.cfg("openai").Connected {
		t.Fatal("new key must set Connected=false until Test")
	}
	if err := m.SetActive("openai"); err == nil {
		t.Fatal("disconnected provider cannot be active")
	}
	// v5.8: Muse bridge IS a selectable brain (manual selector);
	// generic MCP stays non-selectable.
	if err := m.SetActive("muse"); err != nil {
		t.Fatal("muse brain must be selectable")
	}
	if err := m.SetActive("mcp"); err == nil {
		t.Fatal("generic mcp cannot be active brain")
	}
	if err := m.SetActive("orbital"); err != nil {
		t.Fatal("orbital always allowed")
	}
	for _, st := range m.Statuses() {
		if st.RedirectURI != "" && st.OAuthState != "waiting" {
			t.Fatalf("redirect only while waiting in payload: %q", st.RedirectURI)
		}
	}
}

func TestConnectionModelExists(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-x" {
			w.WriteHeader(401)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(body, &req)
		if req.Model != "other-model" {
			w.WriteHeader(404)
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"OK"}}]}`))
	}))
	defer srv.Close()
	m, _ := testManager(t)
	if err := m.Save("openai-compatible", srv.URL+"/v1", "missing-model", "sk-x", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if ok, msg := m.TestConnection("openai-compatible"); ok || msg == "" {
		t.Fatalf("missing model must fail: %v %s", ok, msg)
	}
	if err := m.Save("openai-compatible", srv.URL+"/v1", "other-model", "sk-x", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if ok, _ := m.TestConnection("openai-compatible"); !ok {
		t.Fatal("existing model + auth must pass")
	}
}
