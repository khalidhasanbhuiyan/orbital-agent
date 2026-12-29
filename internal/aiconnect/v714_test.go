package aiconnect

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestV714HFTokenPasteNoClientID(t *testing.T) {
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"OK"}}],"model":"test"}`))
	}))
	defer srv.Close()
	m, _ := testManager(t)
	if err := m.Save("huggingface", srv.URL, "meta-llama/Llama-3.1-8B-Instruct", "hf_testtoken", "", "", ""); err != nil {
		t.Fatal(err)
	}
	for _, st := range m.Statuses() {
		if st.ID == "huggingface" {
			if st.Auth != "oauth_or_key" || !st.KeySaved || st.ClientID != "" {
				t.Fatalf("status %+v", st)
			}
			if !strings.Contains(st.HelpEN, "No client_id needed") {
				t.Fatal(st.HelpEN)
			}
		}
	}
	ok, msg := m.TestConnection("huggingface")
	if !ok || auth != "Bearer hf_testtoken" {
		t.Fatalf("ok=%v auth=%q msg=%s", ok, auth, msg)
	}
	// OAuth without client_id gives token path, not dead end
	if err := m.StartOAuth("huggingface"); err == nil || !strings.Contains(err.Error(), "paste a token") {
		t.Fatalf("oauth err %v", err)
	}
}
func TestV714HFTokenPageURL(t *testing.T) {
	m, _ := testManager(t)
	var got string
	m.OpenBrowser = func(u string) { got = u }
	m.OpenHFTokenPage()
	if got != "https://huggingface.co/settings/tokens" {
		t.Fatal(got)
	}
}
