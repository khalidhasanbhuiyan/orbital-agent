package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// v6.9 minimal UI + every-button audit: each control in index.html must
// be wired in app.js, each /api path app.js calls must have a Go route,
// no duplicates/raw links, one Settings, one scroll, 4 big actions.
func TestV69MinimalUIEveryButtonWired(t *testing.T) {
	htmlB, _ := os.ReadFile("internal/web/static/index.html")
	jsB, _ := os.ReadFile("internal/web/static/app.js")
	cssB, _ := os.ReadFile("internal/web/static/style.css")
	html, js, css := string(htmlB), string(jsB), string(cssB)

	// v7.15: 4 essential big buttons (Live screen, Voice, Live call,
	// Stop; Connect beside Brain selector, Ask box replaces Chat).
	if n := strings.Count(html, `class="action-btn`); n != 3 {
		t.Fatalf("action buttons = %d, want 3 (Live removed v7.28.3)", n)
	}
	for _, id := range []string{"btnVoice", "btnLiveVoice", "btnConnect", "btnStop"} {
		if !strings.Contains(html, `id="`+id+`"`) {
			t.Fatalf("missing essential button %s", id)
		}
	}
	if strings.Contains(html, `id="btnChat"`) || strings.Contains(js, `"btnChat"`) {
		t.Fatal("removed Chat button still referenced")
	}
	if !strings.Contains(html, `<form id="chatForm" class="text-row hidden"`) {
		t.Fatal("v7.1 Ask box starts hidden; keyboard opens Ask-only")
	}
	// Compact chat-history -/square toggle (not a 5th action button).
	if !strings.Contains(html, `id="btnChatHistoryToggle"`) ||
		!strings.Contains(html, `aria-controls="chatStream"`) ||
		!strings.Contains(js, `$("btnChatHistoryToggle").addEventListener`) {
		t.Fatal("chat history toggle missing/unwired")
	}
	if strings.Count(html, `id="chatForm"`) != 1 || strings.Count(html, "<details") != 3 {
		t.Fatal("want exactly one Ask box and separate collapsed Brain + Updates + Settings panels")
	}
	// v7.23 big mode: expanded panel + big chatStream + big settings
	// = 3 panel rules, but only ONE panel scroller visible at a time
	// (settings open replaces chat via :has). Palette list + sidebar
	// Recents are separate surfaces that scroll instead of clipping.
	if strings.Count(css, "overflow-y: auto") != 6 ||
		!strings.Contains(css, `body[data-mode="big"] .chat-stream {`) ||
		!strings.Contains(css, `body[data-mode="big"]:has(#settingsBox[open]) .chat-stream`) {
		t.Fatal("want one visible scroll area per mode (3 mode-scoped rules)")
	}
	// Removed duplicates / dead / raw-link controls stay removed.
	for _, dead := range []string{"btnBrainCopyConnect", "chkGuideMode", "btnVoiceSetup",
		"btnConnectRetry", "relayUrl", "btnRelaySave", "sub-details"} {
		if strings.Contains(html, dead) || strings.Contains(js, dead) {
			t.Fatalf("duplicate/dead control %s still present", dead)
		}
	}
	if strings.Contains(html, "http://") || strings.Contains(html, "https://") {
		t.Fatal("raw link in UI")
	}
	// Brain + Guide live inside the one Settings; badge one line w/ status.
	if strings.Index(html, `id="brainSelect"`) > strings.Index(html, `id="chatForm"`) ||
		strings.Index(html, `id="btnGuide"`) < strings.Index(html, `id="settingsBox"`) {
		t.Fatal("v7.1 brain selector at top beside Ask; guide inside Settings")
	}
	if !(strings.Index(html, `id="statusDetail"`) < strings.Index(html, `id="brainBadge"`) &&
		strings.Index(html, `id="brainBadge"`) < strings.Index(html, `id="waveform"`)) {
		t.Fatal("brain badge must be on the status line")
	}
	// Comfortable targets.
	for _, want := range []string{"min-height: 52px", "width: 38px; height: 38px", "min-height: 36px"} {
		if !strings.Contains(css, want) {
			t.Fatalf("css missing target size %s", want)
		}
	}

	// EVERY control wired: id appears in app.js, and (listener bound
	// directly, via id-array loop, form submit, or variable alias).
	ctrlRe := regexp.MustCompile(`<(?:button|input|select|textarea)[^>]*\bid="([^"]+)"`)
	seen := map[string]bool{}
	for _, m := range ctrlRe.FindAllStringSubmatch(html, -1) {
		id := m[1]
		if seen[id] {
			t.Fatalf("duplicate control id %s", id)
		}
		seen[id] = true
		if id == "btnSend" { // form submit button
			if !strings.Contains(js, `$("chatForm").addEventListener("submit"`) {
				t.Fatal("btnSend: chatForm submit not wired")
			}
			continue
		}
		if !strings.Contains(js, `"`+id+`"`) {
			t.Fatalf("control %s never referenced in app.js (dead button)", id)
		}
		wired := strings.Contains(js, `$("`+id+`").addEventListener`) ||
			strings.Contains(js, `["`+id+`"`) || // id-array loop (voiceLang*)
			strings.Contains(js, `$(id).addEventListener`)
		if !wired {
			// variable alias: const x = $("id") ... x.addEventListener
			alias := regexp.MustCompile(`(\w+) = \$\("` + id + `"\)`).FindStringSubmatch(js)
			if alias == nil || !strings.Contains(js, alias[1]+".addEventListener") {
				// inputs read on submit/change elsewhere (chatInput)
				if id != "chatInput" {
					t.Fatalf("control %s has no event listener (dead button)", id)
				}
			}
		}
	}
	if len(seen) < 40 {
		t.Fatalf("only %d controls audited", len(seen))
	}
	t.Logf("audited %d controls, all wired", len(seen))

	// EVERY /api path app.js calls must exist as a Go route (non-test).
	goSrc := ""
	_ = filepath.Walk(".", func(p string, info os.FileInfo, err error) error {
		if err == nil && strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") &&
			!strings.Contains(p, "relay-") {
			b, _ := os.ReadFile(p)
			goSrc += string(b)
		}
		return nil
	})
	apiRe := regexp.MustCompile(`"(/api/[a-zA-Z0-9/_-]+)"`)
	apis := map[string]bool{}
	for _, m := range apiRe.FindAllStringSubmatch(js, -1) {
		apis[m[1]] = true
	}
	for api := range apis {
		if !strings.Contains(goSrc, `"`+api+`"`) {
			t.Fatalf("app.js calls %s but no Go route exists (dead button path)", api)
		}
	}
	t.Logf("audited %d api paths, all routed", len(apis))
}
