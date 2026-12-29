package main

import (
	"orbital-agent/internal/config"
	"os"
	"strings"
	"testing"
)

// v7.28.13 P0 animation: motion tokens, waveform RMS fix,
// segmented sliding thumb, toast/popover/dialog motion, theme
// crossfade. Dead orbit-cute/orb-breathe CSS removed.
func TestV72813P0Animation(t *testing.T) {
	if config.Version != "7.28.15" {
		t.Fatal(config.Version)
	}
	cssB, _ := os.ReadFile("internal/web/static/style.css")
	jsB, _ := os.ReadFile("internal/web/static/app.js")
	css, js := string(cssB), string(jsB)
	for _, w := range []string{
		"--mo-fast: 120ms", "--mo-base: 180ms", "--mo-panel: 260ms",
		"--mo-pop: 300ms", "--ease-out: cubic-bezier(.22,1,.36,1)",
		"--ease-in: cubic-bezier(.55,0,1,.45)",
		"--ease-pop: cubic-bezier(.34,1.35,.64,1)",
		".seg-thumb", "segmented.has-thumb .seg-btn.active",
		"@keyframes toast-out", "@keyframes pop-in",
		"@keyframes palette-in", ".dialog::backdrop",
		"html[data-theme-anim]", "prefers-reduced-transparency",
		"scaleX(0)", // mic meter transform, not width
		`body[data-phase="muted"] .waveform span { animation: wave-cute`,
		"@keyframes wave-cute { 0%, 100% { transform: scaleY(.18); } 50% { transform: scaleY(.32); } }",
		"--on-text: #ffffff", // light-mode contrast
		`html[data-theme="normal"][data-color="light"] .pill`,
		"@keyframes orb-live", // gentle orb bob kept
		"saturate(1.65)",      // Liquid Glass tokens unchanged
	} {
		if !strings.Contains(css, w) {
			t.Errorf("style.css missing %q", w)
		}
	}
	// Listening must NOT run a CSS loop over the JS RMS bars.
	if strings.Contains(css, `body[data-phase="listening"] .waveform span { animation`) ||
		strings.Contains(css, `body[data-phase="listening"] .waveform span,`) {
		t.Error("listening waveform CSS loop overrides mic RMS")
	}
	for _, dead := range []string{"orbit-cute", "orb-breathe", "0fps idle"} {
		if strings.Contains(css, dead) {
			t.Errorf("dead CSS/comment still present: %q", dead)
		}
	}
	for _, w := range []string{
		"function initSegThumbs()", "function syncSegThumb(seg)",
		"ResizeObserver", "toast-out", "function popExit(el, done)",
		"data-theme-anim", "smoothWaveLevel", "cancelPopExit",
		`$("micMeterFill").style.transform = "scaleX("`,
	} {
		if !strings.Contains(js, w) {
			t.Errorf("app.js missing %q", w)
		}
	}
	if strings.Contains(js, `$("micMeterFill").style.width`) {
		t.Error("mic meter still animates width")
	}
}
