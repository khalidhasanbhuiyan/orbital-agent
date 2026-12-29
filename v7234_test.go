package main

import (
	"os"
	"strings"
	"testing"
)

// v7.23.4: brain panel scroll, small privacy bar, update bell.
func TestV7234UIContracts(t *testing.T) {
	html, _ := os.ReadFile("internal/web/static/index.html")
	css, _ := os.ReadFile("internal/web/static/style.css")
	js, _ := os.ReadFile("internal/web/static/app.js")
	h, c, j := string(html), string(css), string(js)
	for _, want := range []string{`id="btnNotify"`, `id="notifyBadge"`, `id="notifyCard"`,
		`id="btnPrivacyView"`, `id="btnLearnDeny"`, "Accept our privacy?"} {
		if !strings.Contains(h, want) {
			t.Fatalf("index.html missing %s", want)
		}
	}
	if strings.Contains(h, "chkLearnAgree") {
		t.Fatal("agreement front must have no toggle")
	}
	for _, want := range []string{"#brainPanelBox[open] { min-height: 0; }",
		".privacy-bar", ".notify-badge"} {
		if !strings.Contains(c, want) {
			t.Fatalf("style.css missing %s", want)
		}
	}
	for _, want := range []string{"finishPrivacy(true)", "finishPrivacy(false)",
		`openSettingsPanel("learningShareBox")`, "/api/brains/update/check",
		"/api/update/check", "renderNotify"} {
		if !strings.Contains(j, want) {
			t.Fatalf("app.js missing %s", want)
		}
	}
}
