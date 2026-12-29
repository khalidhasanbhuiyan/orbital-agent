package main

import (
	"os"
	"strings"
	"testing"

	"orbital-agent/internal/brain"
	"orbital-agent/internal/config"
	"orbital-agent/internal/system"
)

func TestV727VersionAndModes(t *testing.T) {
	if config.Version != "7.28.13" {
		t.Fatalf("version %s", config.Version)
	}
	s := config.NewStoreAt(t.TempDir())
	cfg, _ := s.Update(func(c *config.Config) {
		c.ControlMode = "readonly"
		c.SafetyLevel = "ask"
		c.ShareScope = "window"
		c.ShareWindow = "Notepad"
	})
	if cfg.ControlMode != "readonly" || cfg.GuideMode || cfg.SafetyLevel != "ask" || cfg.ShareScope != "window" {
		t.Fatalf("modes not persisted: %+v", cfg)
	}
	cfg, _ = s.Update(func(c *config.Config) { c.ControlMode = "guide" })
	if !cfg.GuideMode {
		t.Fatal("guide controlMode must mirror guideMode")
	}
}

func TestV727WaitContinueUndoPhrases(t *testing.T) {
	for text, want := range map[string]string{
		"wait": "wait", "থামো": "wait", "thamo": "wait",
		"continue": "continue", "চালিয়ে যাও": "continue",
		"undo last": "undo", "আবার করো": "replay",
		"wait, open chrome": "", "continue the video": "",
	} {
		if got := waitContinueCommand(text); got != want {
			t.Errorf("%q = %q want %q", text, got, want)
		}
	}
}

func TestV727ReadOnlyAndDualCheck(t *testing.T) {
	eng := brain.New()
	resp := eng.ContinuePlan([]brain.PlanStep{
		{Action: "type", Text: "hello", Label: "Type hello", Status: "pending"},
	}, "en", brain.ProcessOptions{ReadOnlyMode: true, DualCheck: true})
	if len(resp.Steps) != 1 || resp.Steps[0].Status != "blocked" {
		t.Fatalf("readonly must block type: %+v", resp.Steps)
	}
	if brain.DualCheckStep(brain.PlanStep{Action: "click_at", Target: "2,3", Label: "Click"}, 1) == "" {
		t.Fatal("dual-check must flag out-of-range click")
	}
	if brain.DualCheckStep(brain.PlanStep{Action: "click_at", Target: "0.5,0.5", Label: "Click Delete"}, 1) == "" {
		t.Fatal("dual-check must flag risky label at low tier")
	}
}

func TestV727ShareScopeFailClosedAndCLI(t *testing.T) {
	system.SetShareScope("window", "no-such-window-xyz", [4]int{})
	defer system.SetShareScope("full", "", [4]int{})
	if system.ShareScopeKind() != "window" {
		t.Fatal("share scope not set")
	}
	if cliBrainAvailable("nope") {
		t.Fatal("unknown cli brain must be unavailable")
	}
	html, _ := os.ReadFile("internal/web/static/index.html")
	for _, id := range []string{"selControlMode", "selSafetyLevel", "selShareScope", "btnDoctor", "btnUndoLast", "btnReplayLast"} {
		if !strings.Contains(string(html), id) {
			t.Errorf("missing UI control %s", id)
		}
	}
}
