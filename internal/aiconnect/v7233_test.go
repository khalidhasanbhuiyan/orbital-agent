package aiconnect

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// Save with a changed base URL voids Connected; a definitive
// failed Test clears Connected (secret kept). Model-only change
// keeps Connected (v7.28.2 audit: model switch must not
// disconnect a working login; see v7282_test.go).
func TestV7233SaveChangeAndTestFailureClearConnected(t *testing.T) {
	m, _ := testManager(t)
	if err := m.Save("openai", "https://api.openai.com/v1", "gpt-4o-mini", "sk-test", "", "", ""); err != nil {
		t.Fatal(err)
	}
	m.markConnected("openai", "api_key")
	// Same values: Connected survives.
	if err := m.Save("openai", "https://api.openai.com/v1", "gpt-4o-mini", "", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if !m.cfg("openai").Connected {
		t.Fatal("unchanged save must keep Connected")
	}
	// Model-only change: connection survives.
	if err := m.Save("openai", "https://api.openai.com/v1", "gpt-4o", "", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if !m.cfg("openai").Connected {
		t.Fatal("model-only change must keep Connected")
	}
	m.markConnected("openai", "api_key")
	// Base URL change: void.
	if err := m.Save("openai", "https://api.example.com/v1", "gpt-4o", "", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if m.cfg("openai").Connected {
		t.Fatal("base URL change must clear Connected")
	}

	// Failed test clears Connected.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"bad key"}}`))
	}))
	defer srv.Close()
	if err := m.Save("openai-compatible", srv.URL, "some-model", "sk-test", "", "", ""); err != nil {
		t.Fatal(err)
	}
	m.markConnected("openai-compatible", "api_key")
	if ok, _ := m.TestConnection("openai-compatible"); ok {
		t.Fatal("test against 401 server must fail")
	}
	if m.cfg("openai-compatible").Connected {
		t.Fatal("failed test must clear Connected")
	}
	if !m.Creds.Has(credRef("openai-compatible")) {
		t.Fatal("failed test must keep the saved secret")
	}
}
