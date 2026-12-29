package main

import (
	"os"
	"strings"
	"testing"
)

// v7.24.1 audit regressions: Updates panel big-mode CSS, per-item
// badges, new-chat clear, consent default, no hash in update API.
func TestV7241AuditFixes(t *testing.T) {
	css, _ := os.ReadFile("internal/web/static/style.css")
	for _, want := range []string{
		`#updatesPanelBox:not([open])`,
		`#updatesPanelBox[open]`,
		`:has(#updatesPanelBox[open]) .chat-stream`,
		`.nav-badge`,
	} {
		if !strings.Contains(string(css), want) {
			t.Errorf("style.css missing %q", want)
		}
	}
	html, _ := os.ReadFile("internal/web/static/index.html")
	for _, want := range []string{"badgeAppUpdate"} {
		if !strings.Contains(string(html), want) {
			t.Errorf("index.html missing %s", want)
		}
	}
	if strings.Contains(string(html), "learnShareMsg") {
		t.Error("dead learnShareMsg still present")
	}
	js, _ := os.ReadFile("internal/web/static/app.js")
	for _, want := range []string{
		`$("chatStream").replaceChildren()`,
		"badgeAppUpdate",
		"state.notifyRefresh",
		"/api/ai/credits",
	} {
		if !strings.Contains(string(js), want) {
			t.Errorf("app.js missing %q", want)
		}
	}
	main, _ := os.ReadFile("main.go")
	if strings.Contains(string(main), `"sha256": st.SHA256`) {
		t.Error("update API still exposes sha256")
	}
	cfg, _ := os.ReadFile("internal/config/config.go")
	if !strings.Contains(string(cfg), "LearningShareConsent: true") {
		t.Error("consent default ON missing")
	}
}
