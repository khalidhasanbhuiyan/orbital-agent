package main

import (
	"os"
	"strings"
	"testing"

	"orbital-agent/internal/config"
	"orbital-agent/internal/fastcmd"
	"orbital-agent/internal/system"
	"orbital-agent/internal/ui"
)

// v7.28.1 Arena recommendation pass.
func TestV7243ArenaPass(t *testing.T) {
	if config.Version != "7.28.13" {
		t.Fatalf("version %q, want 7.28.12", config.Version)
	}
	if system.MaxNumberedElements != 20 || ui.MaxOverlayItems != 20 || fastcmd.MaxNumber != 20 {
		t.Fatal("show-numbers cap must be 20 everywhere")
	}
	jsB, _ := os.ReadFile("internal/web/static/app.js")
	cssB, _ := os.ReadFile("internal/web/static/style.css")
	js, css := string(jsB), string(cssB)
	if strings.Contains(js, "window.confirm(") {
		t.Fatal("all confirms must use the one confirmDialog component")
	}
	for _, want := range []string{"confirmDialog({", "creditAsOf", "c.low"} {
		if !strings.Contains(js, want) {
			t.Fatalf("app.js missing %q", want)
		}
	}
	if !strings.Contains(css, `body[data-mode="ask"] .brain-top`) {
		t.Fatal("ask HUD must hide model picker")
	}
}
