package muse

import (
	"strings"
	"testing"

	"orbital-agent/internal/config"
	"orbital-agent/internal/security"
)

func auditServer(t *testing.T, mutate func(*config.Config)) *Server {
	t.Helper()
	store := config.NewStoreAt(t.TempDir())
	_, _ = store.Update(func(c *config.Config) {
		c.MuseEnabled = true
		if mutate != nil {
			mutate(c)
		}
	})
	return &Server{Store: store, Approvals: security.NewApprovals(),
		Token: func() string { return "tok" },
		Speak: func(text, lang string) error { return nil }}
}

// Ask-every-time applies on MCP and meta surfaces (speak), not
// only in local brain plans.
func TestAuditMCPAskEveryTime(t *testing.T) {
	s := auditServer(t, func(c *config.Config) { c.SafetyLevel = "ask"; c.DualCheck = false })
	// Ordinary type/open/speak: zero approval in any mode (v7.28.3).
	if got := call(t, s, "type_text", map[string]any{"text": "hello"}); strings.Contains(got, "Approval required") {
		t.Fatalf("ordinary type must not ask: %s", got)
	}
	if got := call(t, s, "open_app", map[string]any{"target": "notepad"}); strings.Contains(got, "Approval required") {
		t.Fatalf("ordinary open must not ask: %s", got)
	}
	if got := call(t, s, "desktop_speak", map[string]any{"text": "hello"}); strings.Contains(got, "Approval required") {
		t.Fatalf("ordinary speak must not ask: %s", got)
	}
}

// DualCheck applies on MCP: tier2 risky targets and unidentified
// clicks ask even with Safe Mode off.
func TestAuditMCPDualCheck(t *testing.T) {
	s := auditServer(t, func(c *config.Config) { c.SafeMode = false; c.DualCheck = true })
	if got := call(t, s, "open_app", map[string]any{"target": "evil.exe"}); !strings.Contains(got, "Approval required") {
		t.Fatalf("risky open must ask: %s", got)
	}
	if got := call(t, s, "desktop_act", map[string]any{"action": "click", "x": 100, "y": 100, "label": "OK"}); strings.Contains(got, "Approval required") {
		t.Fatalf("ordinary click must not ask: %s", got)
	}
	if got := call(t, s, "press_hotkey", map[string]any{"combo": "shift+delete"}); !strings.Contains(got, "Approval required") {
		t.Fatalf("destructive hotkey must ask: %s", got)
	}
}

// Read-only blocks mutating MCP actions at dispatch.
func TestAuditMCPReadOnly(t *testing.T) {
	s := auditServer(t, func(c *config.Config) { c.ControlMode = "readonly"; c.DualCheck = false })
	if got := call(t, s, "type_text", map[string]any{"text": "hello"}); !strings.Contains(got, "Blocked") {
		t.Fatalf("readonly type must block: %s", got)
	}
	if got := call(t, s, "open_app", map[string]any{"target": "notepad"}); !strings.Contains(got, "Blocked") {
		t.Fatalf("readonly open must block: %s", got)
	}
}
