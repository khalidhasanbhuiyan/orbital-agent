package main

import (
	"testing"

	"orbital-agent/internal/brain"
)

// Coverage P0-3 at plan level: provider click_at with risky label
// survives mapping and tiers Tier 3; named click is dropped (counted
// as partial by caller), never blind-executed.
func TestCoverageProviderClickTierAndDrops(t *testing.T) {
	plan, ok := parseProviderPlan(`{"reply":"ok","steps":[
		{"action":"click_at","target":"0.90,0.90","label":"Click Send"},
		{"action":"click_at","target":"Send button","label":"Click Send"},
		{"action":"window","target":"chrome","label":"Switch to Chrome"},
		{"action":"clipboard","text":"note text","label":"Save note"},
		{"action":"download_file","target":"x","label":"Download"}]}`)
	if !ok {
		t.Fatal("parse plan")
	}
	steps := stepsFromPlan(plan, "send it")
	if len(steps) != 3 {
		t.Fatalf("steps=%d want 3 (named click + unknown dropped): %+v", len(steps), steps)
	}
	if brain.StepTier(steps[0]) != 3 {
		t.Fatalf("provider click_at Send tier=%d want 3", brain.StepTier(steps[0]))
	}
	if steps[1].Action != "window" || steps[2].Action != "clipboard" {
		t.Fatalf("window/clipboard must map: %+v", steps)
	}
}

// v6 switch_window/note map to executable window/clipboard steps.
func TestCoverageV6WindowNoteMap(t *testing.T) {
	plan, ok := parseBrainV6Plan(`{"mode":"command","intent":"switch","confidence":0.9,"steps":[
		{"action":"switch_window","target":"chrome"},
		{"action":"note","value":"hello note"}],"reply":"ok"}`)
	if !ok {
		t.Fatal("parse v6 plan")
	}
	steps := mapBrainV6Steps(plan)
	if len(steps) != 2 || steps[0].Action != "window" || steps[1].Action != "clipboard" {
		t.Fatalf("v6 map: %+v", steps)
	}
	for _, s := range steps {
		if err := brain.ValidateStep(s); err != nil {
			t.Fatalf("mapped step invalid: %+v %v", s, err)
		}
	}
}
