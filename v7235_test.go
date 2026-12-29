package main

import (
	"os"
	"strings"
	"testing"

	"orbital-agent/internal/config"
)

// v7.24.0: Orbital+Brain Update together, bottom-left Settings.
func TestV7235UIContracts(t *testing.T) {
	if config.Version != "7.28.15" {
		t.Fatalf("version %q, want 7.28.12", config.Version)
	}
	html, _ := os.ReadFile("internal/web/static/index.html")
	js, _ := os.ReadFile("internal/web/static/app.js")
	i18n, _ := os.ReadFile("internal/web/static/i18n.js")
	h, j, i := string(html), string(js), string(i18n)
	for _, want := range []string{`id="updatesPanelBox"`, `id="updatesBox"`, `id="brainUpdateBox"`,
		`id="btnUpdateIcon"`, `id="navSettings"`, "Orbital Update", "Brain Update"} {
		if !strings.Contains(h, want) {
			t.Fatalf("index.html missing %s", want)
		}
	}
	if strings.Contains(h, "App Update") || strings.Contains(h, `id="navProfile"`) {
		t.Fatal("App Update label / bottom Orbital profile must be gone")
	}
	// Both update boxes inside the one Updates panel, before Settings.
	up := strings.Index(h, `id="updatesPanelBox"`)
	if !(up < strings.Index(h, `id="updatesBox"`) &&
		strings.Index(h, `id="updatesBox"`) < strings.Index(h, `id="brainUpdateBox"`) &&
		strings.Index(h, `id="brainUpdateBox"`) < strings.Index(h, `id="settingsBox"`)) {
		t.Fatal("Orbital+Brain update must sit together in Updates panel")
	}
	// Sidebar: ONE Update button only.
	if strings.Contains(h, `id="navBrainUpdate"`) {
		t.Fatal("separate Brain Update nav button must be gone")
	}
	for _, want := range []string{`togglePanel("updatesPanelBox")`,
		`togglePanel("settingsBox")`} {
		if !strings.Contains(j, want) {
			t.Fatalf("app.js missing %s", want)
		}
	}
	if !strings.Contains(i, `updates_title: "Orbital Update"`) {
		t.Fatal("i18n updates_title must be Orbital Update")
	}
}
