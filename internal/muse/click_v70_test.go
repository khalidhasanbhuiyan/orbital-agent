package muse

import (
	"strings"
	"testing"

	"orbital-agent/internal/config"
	"orbital-agent/internal/security"
)

// v7.0 audit S3: a benign caller label must not downgrade a click in
// a risky/sensitive window; the label can only raise the tier.
func TestV70ClickLabelCannotDowngrade(t *testing.T) {
	store := config.NewStoreAt(t.TempDir())
	_, _ = store.Update(func(c *config.Config) { c.DualCheck = false })
	s := &Server{Store: store, Approvals: security.NewApprovals(),
		Token: func() string { return "tok" }}
	old := clickContextTitle
	defer func() { clickContextTitle = old }()

	click := func(label string) string {
		return call(t, s, "desktop_act", map[string]any{
			"action": "click", "x": 100, "y": 100, "label": label})
	}
	// Risky window + benign label: still asks.
	clickContextTitle = func() string { return "Checkout - Payment" }
	if got := click("OK"); !strings.Contains(got, "Approval required") {
		t.Fatalf("benign label in payment window must ask: %s", got)
	}
	// Sensitive window + benign label: asks, title not leaked in card.
	clickContextTitle = func() string { return "Sign in - Bank" }
	if got := click("Continue"); !strings.Contains(got, "Approval required") ||
		strings.Contains(got, "Bank") {
		t.Fatalf("sensitive window click must ask without leaking title: %s", got)
	}
	// Ordinary window + risky label: label raises tier, asks.
	clickContextTitle = func() string { return "Notes - Notepad" }
	if got := click("Delete file"); !strings.Contains(got, "Approval required") {
		t.Fatalf("risky label must ask: %s", got)
	}
	// Ordinary window + benign label: v4.2 autonomy, executes.
	if got := click("OK"); strings.Contains(got, "Approval required") {
		t.Fatalf("ordinary click must execute: %s", got)
	}
	// Orbital's own foreground title is not a sensitive window.
	clickContextTitle = func() string { return "Orbital Agent" }
	if got := click("OK"); strings.Contains(got, "Approval required") {
		t.Fatalf("own-window title must not force approval: %s", got)
	}
}
