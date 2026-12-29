package main

import "testing"

func TestBrainV6GateStepMapping(t *testing.T) {
	plan, ok := parseBrainV6Plan(`{"mode":"command","intent":"volume_down","confidence":0.9,"steps":[{"action":"set_volume","target":"","value":"-20"}],"reply":"Lowering."}`)
	if !ok || plan.Mode != "command" {
		t.Fatalf("parse: %+v %v", plan, ok)
	}
	steps := mapBrainV6Steps(plan)
	if len(steps) != 1 || steps[0].Action != "media" || steps[0].Target != "vol_down" {
		t.Fatalf("volume steps: %+v", steps)
	}
	// Shell / verify / ask_user never become executable steps.
	plan, _ = parseBrainV6Plan(`{"mode":"command","intent":"x","confidence":0.99,"steps":[{"action":"shell","target":"rm -rf /","value":""},{"action":"verify","target":"screen","value":""},{"action":"ask_user","target":"","value":"confirm?"}],"reply":""}`)
	if steps := mapBrainV6Steps(plan); len(steps) != 0 {
		t.Fatalf("unsafe steps leaked: %+v", steps)
	}
	// Named click (no coordinates) is dropped, never blind-clicked.
	plan, _ = parseBrainV6Plan(`{"mode":"command","intent":"play","confidence":0.9,"steps":[{"action":"open_url","target":"https://youtube.com","value":""},{"action":"click","target":"search","value":""},{"action":"type","target":"","value":"gan"},{"action":"key","target":"enter","value":""}],"reply":""}`)
	steps = mapBrainV6Steps(plan)
	if len(steps) != 3 || steps[0].Action != "open" ||
		steps[1].Action != "type" || steps[1].Text != "gan" ||
		steps[2].Action != "hotkey" {
		t.Fatalf("mixed steps: %+v", steps)
	}
	// Plain chat text is not a plan.
	if _, ok := parseBrainV6Plan("Ami bhalo achi, tumi kemon acho?"); ok {
		t.Fatal("chat text must not parse as plan")
	}
}

func TestBrainV6BareConfirm(t *testing.T) {
	for _, s := range []string{"ha koro", "হ্যাঁ করো", "ok do it", "koro"} {
		if !isBareConfirm(s) {
			t.Fatalf("%q should be bare confirm", s)
		}
	}
	for _, s := range []string{"calculator kholo", "ha calculator kholo", ""} {
		if isBareConfirm(s) {
			t.Fatalf("%q must not be bare confirm", s)
		}
	}
}

// v7.22 gate-eval fixes (2026-12-27): chat slips must not execute,
// dropped-step commands must fall back or ask honestly.
func TestBrainV6GateEvalFixes(t *testing.T) {
	// Media next/previous mapping.
	plan, _ := parseBrainV6Plan(`{"mode":"command","intent":"next","confidence":0.96,"steps":[{"action":"next","target":"","value":""}],"reply":"Next."}`)
	if steps := mapBrainV6Steps(plan); len(steps) != 1 || steps[0].Action != "media" || steps[0].Target != "next" {
		t.Fatalf("next steps: %+v", steps)
	}
	// Dropped-action fallback: slow laptop -> Task Manager diagnose.
	plan, _ = parseBrainV6Plan(`{"mode":"command","intent":"speed_up","confidence":0.9,"steps":[{"action":"command","target":"","value":"seamless"}],"reply":"Speeding up."}`)
	if steps, _ := deterministicFallback("laptop slow hoye geche", plan); len(steps) != 1 || steps[0].Target != "task manager" {
		t.Fatalf("slow fallback: %+v", steps)
	}
	// Vague ask_user preserved.
	plan, _ = parseBrainV6Plan(`{"mode":"command","intent":"do_task","confidence":0.9,"steps":[{"action":"verify","target":"screen","value":""},{"action":"ask_user","target":"","value":"which?"}],"reply":""}`)
	if !planAsksUser(plan) {
		t.Fatal("ask_user not detected")
	}
}
