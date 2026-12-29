package main

import (
	"os"
	"strings"
	"testing"

	"orbital-agent/internal/ui"
)

// v7.1: pill mic starts voice; keyboard opens ONLY the Ask Orbital
// box; expand icon beside keyboard opens the full panel; visible
// Enter button + Enter key send. Chat history -/square kept, no
// Chat button.
func TestV71AskOnlyMode(t *testing.T) {
	if !ui.PillAsk.Valid() {
		t.Fatal("PillAsk must be a valid state")
	}
	if w, h := ui.PillSize(ui.PillAsk); w != 320 || h != 236 {
		t.Fatalf("PillAsk size %dx%d, want 320x236", w, h)
	}
	if !ui.SizeInBand(ui.PillAsk, 96, 1920, 1080, 320, 236) {
		t.Fatal("PillAsk size must be in its band")
	}
	for _, tr := range [][2]ui.PillState{
		{ui.PillBar, ui.PillAsk}, {ui.PillAsk, ui.PillBar},
		{ui.PillAsk, ui.PillExpanded}, {ui.PillExpanded, ui.PillAsk},
		{ui.PillAsk, ui.PillListening},
	} {
		if !ui.CanPillTransition(tr[0], tr[1]) {
			t.Errorf("transition %s -> %s must be allowed", tr[0], tr[1])
		}
	}
	// Outside click collapses Ask-only too, but never while typing.
	if !ui.ShouldCollapseOnOutsideClick(ui.PillAsk, ui.CollapseGuards{}) {
		t.Fatal("ask must collapse on outside click")
	}
	if ui.ShouldCollapseOnOutsideClick(ui.PillAsk, ui.CollapseGuards{Typing: true}) {
		t.Fatal("ask must not collapse while typing")
	}
}

func TestV71PillMicKeyboardExpandEnter(t *testing.T) {
	htmlB, _ := os.ReadFile("internal/web/static/index.html")
	jsB, _ := os.ReadFile("internal/web/static/app.js")
	cssB, _ := os.ReadFile("internal/web/static/style.css")
	html, js, css := string(htmlB), string(jsB), string(cssB)

	// Order in the bar: mic, keyboard, expand, X.
	order := []string{`id="btnMic"`, `id="btnTextToggle"`, `id="btnExpand"`, `id="btnMinimize"`}
	for i := 1; i < len(order); i++ {
		if strings.Index(html, order[i-1]) > strings.Index(html, order[i]) {
			t.Fatalf("pill order wrong: %s must come before %s", order[i-1], order[i])
		}
	}
	if !strings.Contains(js, `$("btnMic").addEventListener("click", onVoiceButton)`) {
		t.Fatal("pill mic must start voice mode")
	}
	// Keyboard = Ask-only; no path from keyboard to expanded.
	if !strings.Contains(js, `setMode("ask")`) ||
		strings.Contains(js, `if (state.mode === "pill") setMode("expanded")`) {
		t.Fatal("keyboard must open Ask-only, never the full panel")
	}
	if !strings.Contains(css, `body[data-mode="ask"] .expanded { display: none !important; }`) {
		t.Fatal("ask mode must hide the full panel")
	}
	// Visible Enter button + Enter key.
	if !strings.Contains(html, `data-i18n="send">Enter</span>`) ||
		!strings.Contains(html, `enterkeyhint="send"`) {
		t.Fatal("visible Enter button missing from Ask box")
	}
	if !strings.Contains(js, `ev.key === "Enter"`) || !strings.Contains(js, "requestSubmit()") {
		t.Fatal("Enter key must send")
	}
	// Brain selector at top beside Ask, before chatForm, not in Settings.
	if !(strings.Index(html, `id="brainSelect"`) < strings.Index(html, `id="chatForm"`) &&
		strings.Index(html, `id="brainSelect"`) < strings.Index(html, `id="settingsBox"`)) {
		t.Fatal("brain selector must be at top beside Ask, not buried in Settings")
	}
	if !strings.Contains(css, `body[data-mode="ask"] .brain-top`) {
		t.Fatal("brain selector must show in Ask-only mode")
	}
	// Kept: chat history toggle, no Chat button.
	if !strings.Contains(html, `id="btnChatHistoryToggle"`) || strings.Contains(html, `id="btnChat"`) {
		t.Fatal("chat history toggle kept / Chat button removed")
	}
}
