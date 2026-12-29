package main

import (
	"orbital-agent/internal/config"
	"os"
	"strings"
	"testing"
)

func TestV72812LiquidGlassSafeOff(t *testing.T) {
	if config.Version != "7.28.19" {
		t.Fatal(config.Version)
	}
	css, _ := os.ReadFile("internal/web/static/style.css")
	js, _ := os.ReadFile("internal/web/static/app.js")
	main, _ := os.ReadFile("main.go")
	for _, w := range []string{`data-color="light"`, `translateX(4px)`, `saturate(1.65)`, `prefers-reduced-transparency`, `forced-colors`} {
		if !strings.Contains(string(css), w) {
			t.Error(w)
		}
	}
	if !strings.Contains(string(js), "--orb-x") || !strings.Contains(string(main), "Safe OFF lawful adult search") {
		t.Error("glass/adult wiring")
	}
}
