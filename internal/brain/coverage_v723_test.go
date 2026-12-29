package brain

import (
	"strings"
	"testing"
)

// Coverage P0-1: window/clipboard/click steps validate + execute path.
func TestCoverageWindowClipboardValidate(t *testing.T) {
	if err := ValidateStep(PlanStep{Action: "window", Target: "chrome"}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStep(PlanStep{Action: "window"}); err == nil {
		t.Fatal("window without target must fail")
	}
	if err := ValidateStep(PlanStep{Action: "clipboard", Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStep(PlanStep{Action: "clipboard"}); err == nil {
		t.Fatal("clipboard without text must fail")
	}
	if err := ValidateStep(PlanStep{Action: "click_at", Target: "0.50,0.50"}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStep(PlanStep{Action: "click_at", Target: "Send button"}); err == nil {
		t.Fatal("named click_at must fail validation, not blind-click")
	}
	if err := ValidateStep(PlanStep{Action: "click", Target: "9,9"}); err == nil {
		t.Fatal("out-of-range click must fail")
	}
	// Clipboard executes for real (Linux/other: may lack xclip in CI;
	// only assert no "Unsupported step").
	res, _ := runStep(&PlanStep{Action: "clipboard", Text: "orbital-note-test"}, "en")
	if res.Message == "Unsupported step" {
		t.Fatal("clipboard still unsupported")
	}
	res, _ = runStep(&PlanStep{Action: "window", Target: "no-such-window-xyz"}, "en")
	if res.OK || res.Message == "Unsupported step" {
		t.Fatalf("window step must fail honestly, got %+v", res)
	}
}

// Coverage P0-3: provider click_at risky label tiers like Muse bridge.
func TestCoverageClickAtRiskyLabelTier(t *testing.T) {
	send := PlanStep{Action: "click_at", Target: "0.90,0.90", Label: "Click Send"}
	if StepTier(send) != 3 {
		t.Fatalf("click_at Send label tier=%d want 3", StepTier(send))
	}
	play := PlanStep{Action: "click_at", Target: "0.50,0.50", Label: "Click Play"}
	if StepTier(play) != 1 {
		t.Fatalf("click_at Play tier=%d want 1", StepTier(play))
	}
	del := PlanStep{Action: "click_at", Target: "0.10,0.10", Label: "Delete file"}
	if StepTier(del) != 3 {
		t.Fatal("click_at Delete label must be Tier3")
	}
}

// Coverage P0-2: approval classes map to Tier-3 steps with cards,
// never reply-only "approval needed" dead ends.
func TestCoverageApprovalClasses(t *testing.T) {
	for intent, want := range map[string]string{
		"shutdown": "shutdown /s", "restart": "shutdown /r",
		"sleep": "SetSuspendState", "hibernate": "shutdown /h",
		"sign_out": "shutdown /l",
	} {
		st := obStep(intent, "", intent)
		if st.Action != "shell" || !strings.Contains(st.Target, want) {
			t.Fatalf("%s -> %+v want shell %q", intent, st, want)
		}
		if StepTier(st) != 3 || !st.RequiresApproval {
			t.Fatalf("%s must be Tier3 flagged: %+v tier=%d", intent, st, StepTier(st))
		}
	}
	st := obStep("delete_file", "", `delete file C:\Users\me\old.txt`)
	if st.Action != "shell" || !strings.Contains(st.Target, "Remove-Item") ||
		!strings.Contains(st.Target, "old.txt") || StepTier(st) != 3 {
		t.Fatalf("delete_file -> %+v", st)
	}
	st = obStep("delete_file", "", "delete that file")
	if st.Action != "reply" {
		t.Fatalf("delete without target must ask, got %+v", st)
	}
	st = obStep("create_folder", "", "create folder named Reports")
	if st.Action != "shell" || !strings.Contains(st.Target, "Reports") {
		t.Fatalf("create_folder -> %+v", st)
	}
	st = obStep("install_app", "vlc", "install vlc")
	if st.Action != "open" || !strings.Contains(st.Target, "ms-windows-store://search") ||
		StepTier(st) != 3 {
		t.Fatalf("install_app -> %+v tier=%d", st, StepTier(st))
	}
	st = obStep("empty_recycle_bin", "", "empty recycle bin")
	if st.Action != "shell" || StepTier(st) != 3 {
		t.Fatalf("empty_recycle_bin -> %+v", st)
	}
}

// Coverage P1-1: toggle intents label honestly as page-open.
func TestCoverageToggleHonestLabel(t *testing.T) {
	for _, intent := range []string{"wifi_off", "brightness_up", "dark_mode"} {
		st := obStep(intent, "", intent)
		if st.Action != "open" || !strings.Contains(st.Label, "toggle is on this page") {
			t.Fatalf("%s -> %+v", intent, st)
		}
	}
}

// False-done helpers.
func TestCoverageFalseDoneHelpers(t *testing.T) {
	done := Response{Steps: []PlanStep{{Status: "done"}, {Status: "done"}}}
	if !AllStepsDone(done) {
		t.Fatal("all done must be true")
	}
	partial := Response{Steps: []PlanStep{{Status: "done"}, {Status: "failed"}}}
	if AllStepsDone(partial) {
		t.Fatal("partial must not be all-done")
	}
	note := PartialNote(partial, "en", 1)
	if !strings.Contains(note, "1 of 2") || !strings.Contains(note, "1 step") {
		t.Fatalf("partial note: %q", note)
	}
	pending := Response{Steps: []PlanStep{{Status: "needs_confirm"}},
		PendingConfirm: &PlanStep{Action: "shell"}}
	if AllStepsDone(pending) || !strings.Contains(PartialNote(pending, "en", 0), "approval") {
		t.Fatal("pending approval must not claim done")
	}
}

// Guard regressions: negation/question never execute (gate untouched).
func TestCoverageGuardRegressions(t *testing.T) {
	e := New()
	for _, in := range []string{"don't close chrome", "chrome bondho koro na",
		"how do I open notepad?", "notepad kivabe khulbo?"} {
		resp := e.Process(in, ProcessOptions{Language: "en"})
		for _, s := range resp.Steps {
			if s.Status == "done" && s.Action != "reply" {
				t.Fatalf("%q executed step %+v", in, s)
			}
		}
		if resp.PendingConfirm != nil {
			t.Fatalf("%q created approval", in)
		}
	}
}
