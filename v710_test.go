package main

import (
	"os"
	"strings"
	"testing"

	"orbital-agent/internal/config"
)

// v7.10 cute living orb + full regression guard: activities present,
// efficiency caps, no square, success/error hooks, relay fallback.
func TestV710CuteOrb(t *testing.T) {
	if config.Version != "7.28.14" {
		t.Fatalf("version %q", config.Version)
	}
	orb, err := os.ReadFile("internal/web/static/orb.js")
	if err != nil {
		t.Fatal(err)
	}
	o := string(orb)
	for _, want := range []string{
		"waving", "spinning", "sleeping", "lookX", "blink", "squash",
		"sparkles", "hover", `pulse === "success"`, `pulse === "error"`,
		"sleeping", "listening", "12 : 24", "lastFrame",
		"visibilitychange", "setInterval",
	} {
		if !strings.Contains(o, want) {
			t.Errorf("orb.js missing %q", want)
		}
	}
	css, _ := os.ReadFile("internal/web/static/style.css")
	c := string(css)
	for _, want := range []string{
		"v7.10 cute living orb: NO square",
		".orb-btn { background: transparent !important",
		"outline: none !important",
	} {
		if !strings.Contains(c, want) {
			t.Errorf("style.css missing %q", want)
		}
	}
	js, _ := os.ReadFile("internal/web/static/app.js")
	j := string(js)
	for _, want := range []string{`orb.pulse("error")`, `orb.pulse("success")`} {
		if !strings.Contains(j, want) {
			t.Errorf("app.js missing %q", want)
		}
	}
	// Relay baked default is safe only with tunnel fallback in code.
	main, _ := os.ReadFile("main.go")
	if !strings.Contains(string(main), "relay first with tunnel fallback") {
		t.Error("relay tunnel fallback missing")
	}
}
