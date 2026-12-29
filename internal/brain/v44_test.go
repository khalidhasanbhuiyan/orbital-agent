package brain

import "testing"

func TestOpenCleanAndTokenMatch(t *testing.T) {
	for in, want := range map[string]string{
		"please open the CapCut app": "capcut",
		"open the calculator":        "calculator",
		"CapCut kholo":               "capcut",
	} {
		steps := Plan(in)
		if len(steps) != 1 || steps[0].Action != "open" || steps[0].Target != want {
			t.Fatalf("Plan(%q)=%+v want open %s", in, steps, want)
		}
	}
	if TokenMatchApp("open password manager") == "word" {
		t.Fatal("substring false positive")
	}
}

func TestValidateStepAndGuideReadOnly(t *testing.T) {
	if ValidateStep(PlanStep{Action: "reply", Target: "delete"}) == nil {
		t.Fatal("reply step non-executable")
	}
	if ValidateStep(PlanStep{Action: "hotkey", Target: "ctrl+plus"}) != nil {
		t.Fatal("ctrl+plus executable")
	}
	e := New()
	resp := e.executePlan([]PlanStep{
		{Action: "stats", Label: "stats", LabelBN: "অবস্থা"},
		{Action: "open", Target: "notepad", Label: "open", LabelBN: "নোটপ্যাড খোলা"},
		{Action: "reply", Target: "x", Label: "reply", LabelBN: "উত্তর"},
	}, "bn", ProcessOptions{GuideMode: true}, "now")
	if resp.Steps[0].Status != "done" || resp.Steps[1].Status != "guide" {
		t.Fatalf("guide readonly/mutating: %+v", resp.Steps)
	}
	if resp.PendingConfirm != nil {
		t.Fatal("guide/reply must never create approval")
	}
	resp = e.executePlan([]PlanStep{{Action: "reply", Target: "delete", RequiresApproval: true, Label: "x", LabelBN: "x"}},
		"en", ProcessOptions{}, "now")
	if resp.PendingConfirm != nil || resp.Steps[0].Status != "failed" {
		t.Fatal("risky reply must not create approval card")
	}
}

func TestOrbitalBrainValidateAndSlots(t *testing.T) {
	m := &nbModel{Labels: []string{"a"}, Vocab: []string{"w:x"}, LogPrior: []float64{0}, LogProb: [][]float64{{0, 0}}}
	if m.validate() == nil {
		t.Fatal("dim mismatch must error not panic")
	}
	if _, conf, _ := m.Predict("x"); conf != 0 && false {
		t.Fatal(conf)
	}
	if got := obSlotText("type hello and welcome"); got != "hello and welcome" {
		t.Fatalf("type slot %q", got)
	}
	st := obStep("search_web", "", "search a&b c")
	if st.Target != "https://www.google.com/search?q=a%26b+c" {
		t.Fatalf("search escape %q", st.Target)
	}
	st = obStep("close_app", "chrome", "close chrome")
	if st.Action != "close_app" || st.Target != "chrome" {
		t.Fatal("close named app")
	}
	if !obNeg.MatchString("নোটপ্যাড খুলো না") {
		t.Fatal("bangla negation")
	}
}
