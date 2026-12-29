package muse

import (
	"encoding/base64"
	"encoding/hex"
	"net/http/httptest"
	"strings"
	"testing"

	"orbital-agent/internal/config"
	"orbital-agent/internal/relay"
	"orbital-agent/internal/security"
)

func TestShortLink(t *testing.T) {
	// Real pairing tokens are orb_ + 24-byte hex (config.GenerateToken).
	raw := make([]byte, 24)
	for i := range raw {
		raw[i] = byte(i + 1)
	}
	tok := "orb_" + hex.EncodeToString(raw)
	link := ShortLink("https://orbital-relay.example.workers.dev/mcp?room=abc", tok)
	want := "https://orbital-relay.example.workers.dev/c/" + base64.RawURLEncoding.EncodeToString(raw)
	if link != want {
		t.Fatalf("link=%q want %q", link, want)
	}
	// The relay rebuilds orb_ + hex from the link segment; room and
	// relay secret derive from the full token, so the rebuilt token
	// must match exactly or production links 401.
	seg := strings.TrimPrefix(link, "https://orbital-relay.example.workers.dev/c/")
	decoded, err := base64.RawURLEncoding.DecodeString(seg)
	if err != nil {
		t.Fatal(err)
	}
	rebuilt := "orb_" + hex.EncodeToString(decoded)
	if rebuilt != tok || relay.RoomFor(rebuilt) != relay.RoomFor(tok) ||
		relay.RelaySecret(rebuilt) != relay.RelaySecret(tok) {
		t.Fatalf("rebuilt token %q does not derive the same room/secret", rebuilt)
	}
	for _, bad := range [][2]string{
		{"https://x.example/other", tok},
		{"http://x.example/mcp", tok},
		{"https://x.example/mcp", "zz"},
		{"https://x.example/mcp", hex.EncodeToString(make([]byte, 8))},
		{"https://x.example/mcp", "orb_" + strings.ToUpper(hex.EncodeToString(raw))},
	} {
		if got := ShortLink(bad[0], bad[1]); got != "" {
			t.Fatalf("ShortLink(%q,%q)=%q want empty", bad[0], bad[1], got)
		}
	}
}

func TestBridgeInstructionsInSetupPrompt(t *testing.T) {
	ins := BridgeInstructions()
	for _, want := range []string{"desktop_ping", "orbital_reply", "capture_screen_chunk", "Keep the link"} {
		if !strings.Contains(ins, want) {
			t.Fatalf("instructions missing %q", want)
		}
	}
	if !strings.Contains(SetupPrompt("https://x/mcp", "tok"), ins) {
		t.Fatal("old paste lost the instructions")
	}
}

func TestInitializeCarriesInstructions(t *testing.T) {
	store := config.NewStoreAt(t.TempDir())
	_, _ = store.Update(func(c *config.Config) { c.MuseEnabled = true })
	s := &Server{Store: store, Approvals: security.NewApprovals(), Token: func() string { return "tok" }}
	req := httptest.NewRequest("POST", "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "orbital_reply") {
		t.Fatalf("initialize %d %s", rec.Code, rec.Body.String()[:200])
	}
}
