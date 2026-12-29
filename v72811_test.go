package main

import (
	"os"
	"strings"
	"testing"

	"orbital-agent/internal/config"
)

// v7.28.12 audit: Muse Configure flow, light theme, compact sidebar.
func TestV72811Audit(t *testing.T) {
	if config.Version != "7.28.15" {
		t.Fatalf("version %q", config.Version)
	}
	htmlB, _ := os.ReadFile("internal/web/static/index.html")
	jsB, _ := os.ReadFile("internal/web/static/app.js")
	cssB, _ := os.ReadFile("internal/web/static/style.css")
	i18nB, _ := os.ReadFile("internal/web/static/i18n.js")
	h, j, css, i18n := string(htmlB), string(jsB), string(cssB), string(i18nB)
	for _, want := range []string{`id="btnMuseConfigure"`, "configureMuse", "Orbital Connection", "https://muse.ai"} {
		if !strings.Contains(h+j, want) {
			t.Errorf("configure flow missing %s", want)
		}
	}
	if !strings.Contains(i18n, "Orbital Connection নামে") {
		t.Error("BN configure paste must name Orbital Connection fully")
	}
	if strings.Contains(css, "background: #ffffff") {
		t.Error("no pure-white page background")
	}
	if strings.Contains(css, "background: #262626") {
		t.Error("dialog/toast must follow light/dark variables")
	}
	for _, want := range []string{`id="btnThemeMode"`, `id="btnUpdateIcon"`, `id="btnSettingsUpdate"`} {
		if !strings.Contains(h, want) {
			t.Errorf("sidebar/settings missing %s", want)
		}
	}
	if strings.Contains(h, `id="navBrainUpdate"`) || strings.Contains(h, `id="navAppUpdate"`) {
		t.Error("separate sidebar update buttons must stay removed")
	}
}
