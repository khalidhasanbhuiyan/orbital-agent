package brain

import "testing"

// v7.28.12 Opensky batch safety + manual GUI.
func TestV7289BatchTruncateAndRepeat(t *testing.T) {
	done := func(a, target string) PlanStep {
		return PlanStep{Action: a, Target: target, Status: "done"}
	}
	// Mutating click then stale coordinate click: truncate.
	steps := []PlanStep{done("click_at", "0.3,0.3"), {Action: "click_at", Target: "0.5,0.5"}}
	if !batchTruncateAt(steps, 1) {
		t.Fatal("stale click after mutating click must truncate")
	}
	// Fresh screenshot in between: allowed.
	steps = []PlanStep{done("click_at", "0.3,0.3"), done("screenshot", ""), {Action: "click_at", Target: "0.5,0.5"}}
	if batchTruncateAt(steps, 2) {
		t.Fatal("click after fresh screenshot must not truncate")
	}
	// Target-locked click re-resolves: allowed.
	steps = []PlanStep{done("open", "browser"), {Action: "click_at", Target: "0.5,0.5", LockName: "Play"}}
	if batchTruncateAt(steps, 1) {
		t.Fatal("locked click must not truncate")
	}
	// Manual GUI planned click: allowed.
	steps = []PlanStep{done("open", "downloads"), {Action: "click_at", Target: "0.86,0.07", Grounding: "manual"}}
	if batchTruncateAt(steps, 1) {
		t.Fatal("manual GUI click must not truncate")
	}
	// Type after click (focus then type) is not a click: allowed.
	steps = []PlanStep{done("click_at", "0.3,0.3"), {Action: "type", Text: "hi"}}
	if batchTruncateAt(steps, 1) {
		t.Fatal("type after click must not truncate")
	}
	// Repeat loop: same nearby click 3rd time.
	steps = []PlanStep{done("click_at", "0.50,0.50"), done("click_at", "0.51,0.50"), {Action: "click_at", Target: "0.50,0.51"}}
	if !repeatLoopAt(steps, 2) {
		t.Fatal("third same click must be a repeat loop")
	}
	// Repeated scroll is normal.
	steps = []PlanStep{done("scroll", "down"), done("scroll", "down"), {Action: "scroll", Target: "down"}}
	if repeatLoopAt(steps, 2) {
		t.Fatal("repeated scroll is not a loop")
	}
}

func TestV7289FindShowManualGUI(t *testing.T) {
	for _, text := range []string{
		"khuje ber kore dao report.pdf",
		"manually scroll kore khujo notes.txt",
		"downloads theke setup.exe khuje ber kore dao",
		"স্ক্রল করে খুঁজে বের করে দাও গান.mp3",
	} {
		steps, ok := FindShowSteps(text)
		if !ok {
			t.Fatalf("%q: not a find-show task", text)
		}
		var sawClick, sawScroll, sawShot bool
		for _, st := range steps {
			if st.Action == "shell" {
				t.Fatalf("%q: shell step in manual GUI plan", text)
			}
			if st.Action == "hotkey" && st.Target == "ctrl+f" {
				t.Fatalf("%q: ctrl+f shortcut bypass in manual GUI plan", text)
			}
			switch st.Action {
			case "click_at":
				sawClick = true
				if st.Grounding != "manual" {
					t.Fatalf("%q: search click not marked manual", text)
				}
			case "scroll":
				sawScroll = true
			case "screenshot":
				sawShot = true
			}
		}
		if !sawClick || !sawScroll || !sawShot {
			t.Fatalf("%q: plan missing click/scroll/screenshot verify: %+v", text, steps)
		}
	}
	// Filename letters survive filler stripping.
	steps, ok := FindShowSteps("find letter.pdf")
	if !ok {
		t.Fatal("find letter.pdf not matched")
	}
	found := false
	for _, st := range steps {
		if st.Action == "type" && st.Text == "letter.pdf" {
			found = true
		}
	}
	if !found {
		t.Fatalf("item mangled: %+v", steps)
	}
	if IsManualGUITask("how to find a file?") {
		t.Fatal("question must not be a manual GUI task")
	}
}
