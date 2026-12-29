package muse

import (
	"strings"
	"testing"

	"orbital-agent/internal/config"
	"orbital-agent/internal/security"
)

// v4.8 simulation: a Muse client driving hands/eyes/voice tools.
func TestV48BridgeSimulation(t *testing.T) {
	store := config.NewStoreAt(t.TempDir())
	_, _ = store.Update(func(c *config.Config) { c.DualCheck = false })
	spoke, overlaid := "", ""
	s := &Server{Store: store, Approvals: security.NewApprovals(),
		Token:   func() string { return "tok" },
		Speak:   func(text, lang string) error { spoke = text; return nil },
		Overlay: func(kind string, x, y int, text string) error { overlaid = kind; return nil },
		Status:  func() map[string]any { return map[string]any{"bridgeState": "ready", "provider": "pinggy"} }}
	for name, want := range map[string]string{
		"desktop_ping": "orbital-ok", "desktop_status": "pinggy",
		"approval_status": "[]",
	} {
		if got := call(t, s, name, nil); !strings.Contains(got, want) {
			t.Fatalf("%s: %s", name, got)
		}
	}
	call(t, s, "desktop_speak", map[string]any{"text": "hello", "lang": "en"})
	if spoke != "hello" {
		t.Fatal("speak not routed")
	}
	call(t, s, "overlay_annotate", map[string]any{"kind": "circle", "x": 10, "y": 10})
	if overlaid != "circle" {
		t.Fatal("overlay not routed")
	}
	// Ordinary click executes immediately, no Allow card (Muse selected).
	if got := call(t, s, "desktop_act", map[string]any{"action": "click", "x": 100, "y": 100}); strings.Contains(got, "Approval required") {
		t.Fatalf("ordinary click must not ask approval: %s", got)
	}
	// Risky click still asks.
	if got := call(t, s, "desktop_act", map[string]any{"action": "click", "x": 100, "y": 100, "label": "Pay now"}); !strings.Contains(got, "Approval required") {
		t.Fatalf("risky click must ask: %s", got)
	}
	names := strings.Join(ToolNames(), ",")
	for _, want := range []string{"desktop_status", "desktop_speak", "overlay_annotate", "approval_status", "session_stop"} {
		if !strings.Contains(names, want) {
			t.Fatalf("missing tool %s", want)
		}
	}
	prompt := SetupPrompt("https://x.example/mcp", "SECRETTOK")
	for _, want := range []string{"READY", "desktop_ping", "Bearer SECRETTOK", "hands, eyes and voice"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("copy payload missing %q", want)
		}
	}
}
