package main

import (
	"os"
	"strings"
	"testing"

	"orbital-agent/internal/ui"
)

// v7.8: much smaller floating bar, idle tiny orb docked top-right,
// hover/wake/click expands, cute lightweight animation, plus
// collapsible AI Connect / Local LLM sections.
func TestV78TinyPillAndOrb(t *testing.T) {
	if w, h := ui.PillSize(ui.PillBar); w != 288 || h != 52 {
		t.Fatalf("pill %dx%d, want 288x52", w, h)
	}
	if w, h := ui.PillSize(ui.PillOrb); w != 48 || h != 48 {
		t.Fatalf("orb %dx%d, want 48x48", w, h)
	}
	if w, h := ui.PillSize(ui.PillListening); w != 288 || h != 52 {
		t.Fatalf("listening %dx%d, want 288x52 (controls visible)", w, h)
	}
	// DPI audit: logical sizes scale exactly at 100/125/150/200%.
	for _, c := range []struct{ dpi, pw, ph, ow int }{
		{96, 288, 52, 48}, {120, 360, 65, 60},
		{144, 432, 78, 72}, {192, 576, 104, 96},
	} {
		if w, h := ui.PhysicalSize(ui.PillBar, c.dpi, 1920, 1080); w != c.pw || h != c.ph {
			t.Errorf("pill @%ddpi %dx%d, want %dx%d", c.dpi, w, h, c.pw, c.ph)
		}
		if w, _ := ui.PhysicalSize(ui.PillOrb, c.dpi, 1920, 1080); w != c.ow {
			t.Errorf("orb @%ddpi w=%d, want %d", c.dpi, w, c.ow)
		}
		if !ui.SizeInBand(ui.PillBar, c.dpi, 1920, 1080, c.pw, c.ph) {
			t.Errorf("pill @%ddpi must be in band", c.dpi)
		}
	}
	// Corner dock: orb/pill hug top-right, panel centres.
	if x, y := ui.DockPosition(ui.PillOrb, 1920, 48); x != 1920-48-ui.SnapMargin || y != ui.SnapTop {
		t.Errorf("orb dock (%d,%d), want top-right corner", x, y)
	}
	if x, _ := ui.DockPosition(ui.PillBar, 1920, 288); x != 1920-288-ui.SnapMargin {
		t.Errorf("pill dock x=%d, want top-right corner", x)
	}
	if x, _ := ui.DockPosition(ui.PillExpanded, 1920, 340); x != (1920-340)/2 {
		t.Errorf("panel dock x=%d, want centred", x)
	}
	// Tiny states never get the 320x240 panel floor on small screens.
	if w, h := ui.ClampPhysicalSize(ui.PillOrb, 96, 800, 600, 48, 48); w != 48 || h != 48 {
		t.Errorf("orb clamp %dx%d, want 48x48", w, h)
	}
}

func TestV78IdleShrinkAndAnimation(t *testing.T) {
	js, err := os.ReadFile("internal/web/static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	css, err := os.ReadFile("internal/web/static/style.css")
	if err != nil {
		t.Fatal(err)
	}
	j, c := string(js), string(css)
	for _, want := range []string{
		"const IDLE_SHRINK_MS = 10000",
		"function scheduleIdleShrink()",
		"function idleShrinkBlocked()",
		"state.recording || state.busy", // never hide recording controls
		`if (state.mode === "orb") setMode("pill"); // hover expands`,
		"initIdleShrink();",
		`setMode("pill"); // v7.8 wake expands tiny orb`,
		"initSections();", "body.inert = !expanded",
	} {
		if !strings.Contains(j, want) {
			t.Errorf("app.js missing %q", want)
		}
	}
	for _, want := range []string{
		"@keyframes pill-pop", "@keyframes wave-cute",
		"body[data-mode=\"orb\"] .pill",
		"background: transparent; border-color: transparent",
		".icon-btn { width: 30px; height: 30px", // still clickable
		"prefers-reduced-motion: reduce",
	} {
		if !strings.Contains(c, want) {
			t.Errorf("style.css missing %q", want)
		}
	}
}
