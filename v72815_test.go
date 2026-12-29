package main

import (
	"os"
	"strings"
	"testing"

	"orbital-agent/internal/config"
	"orbital-agent/internal/ui"
)

// v7.28.15 smooth Liquid Glass morph.
func TestV72815Morph(t *testing.T) {
	if config.Version != "7.28.15" {
		t.Fatalf("version %q", config.Version)
	}
	css, _ := os.ReadFile("internal/web/static/style.css")
	js, _ := os.ReadFile("internal/web/static/app.js")
	for _, want := range []string{"water-drop", "glass-morph", "menu-morph", "composer-morph", "voice-morph", "nav-thumb", "ease-gel", "panel-morph"} {
		if !strings.Contains(string(css), want) {
			t.Errorf("css missing %s", want)
		}
	}
	for _, want := range []string{"morphing", "syncNavThumb", "data-from-mode", "pointerover"} {
		if !strings.Contains(string(js), want) {
			t.Errorf("js missing %s", want)
		}
	}
	if ui.EaseOutCubic(0) != 0 || ui.EaseOutCubic(1) != 1 || ui.EaseOutCubic(.5) <= .5 {
		t.Error("ease curve wrong")
	}
	if ui.LerpInt(0, 100, 0) != 0 || ui.LerpInt(0, 100, 1) != 100 {
		t.Error("lerp endpoints wrong")
	}
}
