package brain

import "testing"

func TestV721CloseConfirmRules(t *testing.T) {
	if !IsCloseStep(PlanStep{Action: "window", Target: "close"}) ||
		!IsCloseStep(PlanStep{Action: "close_app", Target: "chrome"}) ||
		IsCloseStep(PlanStep{Action: "open", Target: "chrome"}) {
		t.Fatal("close step detection wrong")
	}
	if !UnsavedWorkRisk("Untitled - Notepad") || !UnsavedWorkRisk("notes • TextEdit") ||
		UnsavedWorkRisk("YouTube - Chrome") {
		t.Fatal("unsaved-work detection wrong")
	}
}
