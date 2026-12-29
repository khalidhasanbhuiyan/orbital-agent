package main

import (
	"os"
	"strings"
	"testing"
)

// v6.2: expanded panel is the ONE scroll area; chat/settings/AI list
// must not have nested scrollbars (user photo: double scroll = hassle).
func TestV62OneScrollArea(t *testing.T) {
	b, err := os.ReadFile("internal/web/static/style.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	// v7.23: 3 mode-scoped panel rules (expanded panel, big chat,
	// big settings), one visible panel scroller at a time, never
	// nested. Plus 2 separate surfaces: Ctrl+K palette list and
	// sidebar Recents (audit: both must scroll, not clip).
	if n := strings.Count(css, "overflow-y: auto"); n != 6 {
		t.Fatalf("overflow-y:auto count = %d, want 6 (3 panel + palette + recents + composer)", n)
	}
	if !strings.Contains(css, `body[data-mode="big"] .chat-stream {`) ||
		!strings.Contains(css, `body[data-mode="big"]:has(#settingsBox[open]) .chat-stream`) {
		t.Fatal("big single-scroll selectors missing")
	}
	if strings.Contains(css, "overflow-x: auto") {
		t.Fatal("no horizontal nested scroll allowed")
	}
	for _, sel := range []string{".chat-stream {", ".settings-body {", "#aiProviderList {"} {
		i := strings.Index(css, sel)
		if i < 0 {
			t.Fatalf("missing %s", sel)
		}
		block := css[i:]
		if j := strings.Index(block, "}"); j >= 0 {
			block = block[:j]
		}
		if strings.Contains(block, "overflow") || strings.Contains(block, "max-height") {
			t.Fatalf("%s must flow in panel scroll, got: %s", sel, block)
		}
	}
	js, err := os.ReadFile("internal/web/static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	// Big mode chatStream is the scroller; JS may pin it to bottom
	// only in big mode (expanded keeps panel scrollIntoView).
	if strings.Contains(string(js), "stream.scrollTop") &&
		!strings.Contains(string(js), `state.mode === "big"`) {
		t.Fatal("chat self-scroll must be big-mode only")
	}
}
