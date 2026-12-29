package main

import (
	"os"
	"strings"
	"testing"
)

// v7.4 cute+minimal (user photos/notes 2026-12-25): recording bar
// animation small + buttons clickable, Action speed one line, Safe
// Mode label only, Voice/AI minimal, Connect beside Brain selector,
// no This-laptop stats, small brain-selected toast, cute orb.
func TestV74CuteMinimalUI(t *testing.T) {
	htmlB, _ := os.ReadFile("internal/web/static/index.html")
	jsB, _ := os.ReadFile("internal/web/static/app.js")
	cssB, _ := os.ReadFile("internal/web/static/style.css")
	i18nB, _ := os.ReadFile("internal/web/static/i18n.js")
	orbB, _ := os.ReadFile("internal/web/static/orb.js")
	html, js, css, i18n, orb := string(htmlB), string(jsB), string(cssB), string(i18nB), string(orbB)

	// Recording bar: small waveform, meter hidden in pill, controls
	// on top and shrunk so Stop/Mute/keyboard/expand/X all fit.
	for _, want := range []string{
		".waveform { height: 16px", ".waveform span { width: 3.5px; height: 14px",
		`body[data-mode="pill"] #micMeter { display: none !important; }`,
		".pill-controls { position: relative; z-index: 2; flex: none; }",
		`.icon-btn { width: 32px; height: 32px`,
		"-webkit-line-clamp: 1",
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("recording-bar css missing %q", want)
		}
	}
	// One-line segmented rows (Action speed / language / theme /
	// voice language): never wrap into a tall blob.
	if !strings.Contains(css, ".segmented { flex-wrap: nowrap") ||
		!strings.Contains(css, ".seg-btn { padding: 5px 9px; min-height: 30px") {
		t.Fatal("segmented rows must stay one line")
	}
	// Safe Mode: label + state + toggle only, no extra explanation.
	if strings.Contains(i18n, "ON restricted: asks Allow") ||
		!strings.Contains(i18n, `safe_mode: "Safe Mode"`) ||
		!strings.Contains(html, `id="safeModeState"`) ||
		!strings.Contains(html, `id="chkSafeMode"`) {
		t.Fatal("Safe Mode must be label+state+toggle only")
	}
	// Connect beside Brain selector (before Ask), strip with
	// Copy/Disconnect/Diagnostics, no Settings connect box.
	brain := strings.Index(html, `id="brainSelect"`)
	conn := strings.Index(html, `id="btnConnect"`)
	ask := strings.Index(html, `id="chatForm"`)
	if !(brain >= 0 && brain < conn && conn < ask) {
		t.Fatal("Connect must sit beside Brain selector, before Ask")
	}
	for _, id := range []string{"connectStrip", "btnConnectCopy", "btnConnectDisconnect", "btnConnectDiag"} {
		if !strings.Contains(html, `id="`+id+`"`) {
			t.Fatalf("connect strip missing %s", id)
		}
	}
	if strings.Contains(html, `id="connectLights"`) || strings.Contains(html, "connect_hint") {
		t.Fatal("old Settings connect box must be gone")
	}
	if strings.Contains(js, `$("settingsBox").open = true; }\n    renderConnectState`) {
		t.Fatal("connect must not dive into Settings")
	}
	// No This-laptop stats anywhere in UI.
	for _, dead := range []string{"statsBox", "statsList", "stats_title", "renderStats"} {
		if strings.Contains(html, dead) || strings.Contains(js, dead) || strings.Contains(i18n, dead) {
			t.Fatalf("stats leftover %s", dead)
		}
	}
	// Voice/AI minimal: no hint paragraphs, test pad hidden until
	// testing, voice language inside Voice box, short mode chips.
	if strings.Contains(html, `data-i18n="ai_hint"`) || strings.Contains(html, `data-i18n="brain_hint"`) ||
		strings.Contains(html, `data-i18n="wake_hint"`) {
		t.Fatal("hint paragraphs must be removed")
	}
	if !strings.Contains(html, `id="actionTestPad" class="action-pad hidden"`) ||
		!strings.Contains(js, `pad.classList.remove("hidden")`) {
		t.Fatal("action test pad must show only while testing")
	}
	voiceBox := strings.Index(html, `data-i18n="voice_title"`)
	voiceLang := strings.Index(html, `data-i18n="voice_lang"`)
	updatesBox := strings.Index(html, `id="learningShareBox"`)
	if !(voiceBox >= 0 && voiceBox < voiceLang && voiceLang < updatesBox) {
		t.Fatal("voice language must live inside Voice box")
	}
	// Small brain-selected toast: short name, mini variant, 1.6s.
	if !strings.Contains(js, "function showToast(text, small)") ||
		!strings.Contains(js, "small ? 1600 : 3400") ||
		!strings.Contains(css, ".toast.small { padding: 4px 10px; font-size: .76rem") ||
		!strings.Contains(i18n, `brain_selected: "✓ {n}"`) {
		t.Fatal("brain-selected toast must be small")
	}
	// Cute orb: eyes/blink/blush, gentler swell.
	if !strings.Contains(orb, "BIG face") || !strings.Contains(orb, "blink") ||
		!strings.Contains(orb, "this.smooth * 0.035") {
		t.Fatal("cute gentle orb missing")
	}
	// Stop toggles to Resume in the same place; no top Resume pill.
	if strings.Contains(html, "btnResume") || strings.Contains(js, "btnResume") ||
		!strings.Contains(js, "function onStopToggle()") ||
		!strings.Contains(js, `$("btnStop").addEventListener("click", onStopToggle)`) ||
		!strings.Contains(js, `$("btnStopPill").addEventListener("click", onStopToggle)`) ||
		!strings.Contains(html, `id="stopLabel"`) ||
		!strings.Contains(css, ".icon-btn.resume") {
		t.Fatal("Stop must toggle to Resume in same place")
	}
	// Soft rounded minimal overall.
	for _, want := range []string{"border-radius: 26px", ".action-btn { min-height: 52px; border-radius: 18px"} {
		if !strings.Contains(css, want) {
			t.Fatalf("cute css missing %q", want)
		}
	}
}
