package aiconnect

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// Model switch must not disconnect a working login: model-only Save
// keeps Connected, transient test failures keep it, definitive
// rejections (404 unknown model / 401) still clear it.
func TestV7282ModelSwitchKeepsConnection(t *testing.T) {
	m, _ := testManager(t)
	if err := m.Save("openai", "https://api.openai.com/v1", "gpt-4o-mini", "sk-test", "", "", ""); err != nil {
		t.Fatal(err)
	}
	m.markConnected("openai", "api_key")
	if err := m.Save("openai", "https://api.openai.com/v1", "gpt-4o", "", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if !m.cfg("openai").Connected {
		t.Fatal("model-only change must not disconnect")
	}
	// Base URL change still voids (different endpoint).
	if err := m.Save("openai", "https://api.example.com/v1", "gpt-4o", "", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if m.cfg("openai").Connected {
		t.Fatal("base URL change must clear Connected")
	}

	for _, tc := range []struct {
		status    int
		connected bool
	}{
		{429, true},  // rate limit: transient
		{503, true},  // server: transient
		{404, false}, // unknown model: definitive
		{401, false}, // bad key: definitive
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(`{"error":{"message":"x"}}`))
		}))
		if err := m.Save("openai-compatible", srv.URL, "some-model", "sk-test", "", "", ""); err != nil {
			t.Fatal(err)
		}
		m.markConnected("openai-compatible", "api_key")
		if ok, _ := m.TestConnection("openai-compatible"); ok {
			t.Fatalf("status %d test must fail", tc.status)
		}
		if got := m.cfg("openai-compatible").Connected; got != tc.connected {
			t.Fatalf("status %d: Connected=%v want %v", tc.status, got, tc.connected)
		}
		srv.Close()
	}
}

// SetActive cancels provider work only on a successful actual
// change: same-brain reselect and failed switches cancel nothing.
func TestV7282SetActiveCancelOnlyOnRealChange(t *testing.T) {
	m, _ := testManager(t)
	m.markConnected("openrouter", "oauth")
	if err := m.SetActive("openrouter"); err != nil {
		t.Fatal(err)
	}
	epoch := m.cancelEpoch
	if err := m.SetActive("openrouter"); err != nil { // same brain
		t.Fatal(err)
	}
	if m.cancelEpoch != epoch {
		t.Fatal("same-brain reselect must not cancel in-flight provider work")
	}
	if err := m.SetActive("openai"); err == nil { // not connected: fails
		t.Fatal("disconnected provider must not become active")
	}
	if m.cancelEpoch != epoch {
		t.Fatal("failed switch must not cancel in-flight provider work")
	}
	if err := m.SetActive("orbital"); err != nil { // real change
		t.Fatal(err)
	}
	if m.cancelEpoch == epoch {
		t.Fatal("real brain change must cancel old provider work")
	}
}
