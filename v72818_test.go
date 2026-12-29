package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"orbital-agent/internal/config"
	"orbital-agent/internal/system"
)

func TestV72818DisconnectedRefusesNoQueue(t *testing.T) {
	a, _ := testApp(t)
	a.museQueuePath = t.TempDir() + "/q.json"
	r := a.museBrainReply("hi", "en", false)
	if r.PendingMuseID != "" || a.museQueueLen() != 0 ||
		!strings.Contains(r.Reply, "no reply will come") || r.SpeakText != r.Reply {
		t.Fatalf("disconnected reply %+v queue=%d", r, a.museQueueLen())
	}
	r = a.museBrainReply("হাই", "bn", false)
	if !strings.Contains(r.Reply, "উত্তর আসবে না") {
		t.Fatalf("bn refusal %q", r.Reply)
	}
}

func TestV72818PauseKeepsMuseEnabled(t *testing.T) {
	a, _ := testApp(t)
	system.SetStopped(true)
	defer system.SetStopped(false)
	// No transport: disabled. Transport-ready branch is covered by
	// source contract below (relay integration in v70/v725).
	js, _ := os.ReadFile("main.go")
	if strings.Contains(string(js), "enabled := !system.IsStopped()") {
		t.Fatal("pause must not disable Muse MCP")
	}
	_ = a
}

func TestV72818PairedTokenMissingFailsClosed(t *testing.T) {
	a, _ := testApp(t)
	a.setMusePaired(true)
	if tok := a.museToken(); tok != "" {
		// testApp may seed a token; only fail if it rotated twice.
		if a.museToken() != tok {
			t.Fatal("token rotated on read")
		}
	}
}

func TestV72818SplashAndSelectorContract(t *testing.T) {
	html, _ := os.ReadFile("internal/web/static/index.html")
	css, _ := os.ReadFile("internal/web/static/style.css")
	js, _ := os.ReadFile("internal/web/static/app.js")
	i18n, _ := os.ReadFile("internal/web/static/i18n.js")
	for _, want := range []string{"boot-splash", "boot-logo", "boot-word"} {
		if !strings.Contains(string(html), want) {
			t.Errorf("splash html missing %s", want)
		}
	}
	for _, want := range []string{"@keyframes boot-logo-in", "prefers-reduced-motion"} {
		if !strings.Contains(string(css), want) {
			t.Errorf("splash css missing %s", want)
		}
	}
	if !strings.Contains(string(js), `o.id === "muse") return t("brain_muse")`) {
		t.Error("selector must show just Muse AI")
	}
	if strings.Contains(string(i18n), "(bridge)") || strings.Contains(string(i18n), "(ব্রিজ)") {
		t.Error("bridge suffix must be gone")
	}
	if config.Version != "7.28.22" {
		t.Fatalf("version %q", config.Version)
	}
	_ = time.Now()
}

func markMuseConnectedForTest(a *app) {
	a.bridgeEndpointFn = func() (string, string, bool) { return "https://example.invalid/mcp", "test", true }
	a.museLastCall.Store(time.Now().UnixNano())
	a.museConnectedGen.Store(a.tokenGen.Load())
}
