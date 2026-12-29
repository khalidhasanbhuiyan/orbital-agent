package brain

import "testing"

func TestBrainV2FuzzyParaphrase(t *testing.T) {
	cases := []struct{ in, wantAction, wantTarget string }{
		{"volum ta baraw bro, gan shunte partesi na", "media", "vol_up"},
		{"screen ta onek ujjol lagche komao", "open", "ms-settings:display"},
		{"notepad khulo", "open", "notepad"},
		{"নোটপ্যাড খুলে দাও তো", "open", "notepad"},
		{"wifi settings kholo", "open", "ms-settings:network-wifi"},
		{"task manager kholo", "open", "taskmgr.exe"},
		{"screenshot tule dao", "screenshot", ""},
		{"gan thamau", "media", "play_pause"},
	}
	for _, c := range cases {
		steps, ask := DefaultBrainPlan(c.in)
		if len(steps) == 0 {
			t.Errorf("%q: no steps, ask=%q", c.in, ask)
			continue
		}
		if steps[0].Action != c.wantAction || (c.wantTarget != "" && steps[0].Target != c.wantTarget) {
			t.Errorf("%q: got %s %s want %s %s", c.in, steps[0].Action, steps[0].Target, c.wantAction, c.wantTarget)
		}
	}
}

func TestBrainV2FallbackChains(t *testing.T) {
	steps, _ := DefaultBrainPlan("capcut kholo")
	if len(steps) == 0 || len(steps[0].Fallbacks) == 0 {
		t.Fatalf("open_app must carry Windows-search fallback: %+v", steps)
	}
	steps, _ = DefaultBrainPlan("display settings kholo")
	if len(steps) == 0 || len(steps[0].Fallbacks) < 2 {
		t.Fatalf("settings must carry fallback chains: %+v", steps)
	}
}

func TestBrainV2ExactObedience(t *testing.T) {
	if steps, ask := DefaultBrainPlan("notepad khulo na"); len(steps) != 0 || ask == "" {
		t.Errorf("negation must not act: steps=%v ask=%q", steps, ask)
	}
	if steps, ask := DefaultBrainPlan("eta koro"); len(steps) != 0 || ask == "" {
		t.Errorf("ambiguous must ask: steps=%v ask=%q", steps, ask)
	}
	steps, _ := DefaultBrainPlan("pc shutdown koro")
	if len(steps) == 0 || !steps[0].RequiresApproval {
		t.Errorf("shutdown must require approval: %+v", steps)
	}
	steps, _ = DefaultBrainPlan("notepad kholo tarpor screenshot nao")
	if len(steps) != 2 {
		t.Errorf("multi-clause want 2 steps got %+v", steps)
	}
}

func TestBrainV2KnowledgeAndCalc(t *testing.T) {
	if _, ask := DefaultBrainPlan("kivabe screenshot nibo"); ask == "" {
		t.Error("how-to must answer from knowledge base")
	}
	steps, _ := DefaultBrainPlan("25 jog 17 hisab koro")
	if len(steps) == 0 || steps[0].Text != "25 + 17 = 42" {
		t.Errorf("calc: %+v", steps)
	}
}
