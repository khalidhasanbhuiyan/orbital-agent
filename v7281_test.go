package main

import (
	"os"
	"strings"
	"testing"

	"orbital-agent/internal/config"
)

// v7.28.12: touchpad two-finger scroll must work on every panel
// (user device: Brain panel only scrolled via scrollbar drag).
func TestV7281WheelScroll(t *testing.T) {
	if config.Version != "7.28.15" {
		t.Fatalf("version %s", config.Version)
	}
	js, _ := os.ReadFile("internal/web/static/app.js")
	for _, want := range []string{"initWheelScroll", `addEventListener("wheel"`, "passive: false", "deltaMode", "scrollBy"} {
		if !strings.Contains(string(js), want) {
			t.Fatalf("app.js missing %s", want)
		}
	}
	css, _ := os.ReadFile("internal/web/static/style.css")
	if strings.Contains(string(css), "overscroll-behavior: contain") {
		t.Fatal("overscroll contain traps wheel chaining")
	}
	if !strings.Contains(string(css), "touch-action: pan-y") {
		t.Fatal("scrollers need touch-action pan-y")
	}
}
