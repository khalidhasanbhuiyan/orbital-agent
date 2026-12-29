package brain

import "testing"

// v6.4 photo bug regression: exact phrases, EN/BN/roman.
func TestV64QuestionNeverOpens(t *testing.T) {
	for _, q := range []string{
		"can you control computer?", "can you control my computer",
		"what can you do?", "how do you control the laptop?",
		"why is control panel open?", "tumi ki computer control korte paro?",
		"তুমি কি কম্পিউটার নিয়ন্ত্রণ করতে পারো?", "control panel ki?",
		"what is control panel?",
	} {
		if steps := Plan(q); len(steps) > 0 {
			t.Errorf("Plan(%q) = %+v, want no action", q, steps)
		}
		steps, ask := DefaultBrainPlan(q)
		for _, st := range steps {
			if st.Action == "open" || st.Action == "close_app" {
				t.Errorf("DefaultBrainPlan(%q) action step %+v ask=%q", q, st, ask)
			}
		}
		if _, ok := deepMatch(q); ok {
			t.Errorf("deepMatch(%q) matched, want none", q)
		}
	}
}

func TestV64CloseNeverOpens(t *testing.T) {
	cases := map[string]string{
		"close control panel":       "control panel",
		"close the control panel":   "control panel",
		"control panel bondho koro": "control panel",
		"কন্ট্রোল প্যানেল বন্ধ করো": "control panel",
		"close notepad":       "notepad",
		"notepad bondho koro": "notepad",
		"নোটপ্যাড বন্ধ করো": "notepad",
		"chrome close koro":            "chrome",
		"can you close control panel?": "control panel",
	}
	for text, want := range cases {
		st, ok := CloseCommandStep(text)
		if !ok || st.Action != "close_app" || st.Target != want {
			t.Errorf("CloseCommandStep(%q) = %+v,%v want close_app %s", text, st, ok, want)
		}
		steps, _ := DefaultBrainPlan(text)
		if len(steps) != 1 || steps[0].Action != "close_app" {
			t.Errorf("DefaultBrainPlan(%q) = %+v want one close_app", text, steps)
		}
		if _, ok := deepMatch(text); ok {
			t.Errorf("deepMatch(%q) matched, want none", text)
		}
	}
}

func TestV64OpenStillWorks(t *testing.T) {
	for _, text := range []string{"open control panel", "control panel kholo", "কন্ট্রোল প্যানেল খোলো", "can you open notepad?", "open notepad", "notepad kholo"} {
		steps, ask := DefaultBrainPlan(text)
		if len(steps) == 0 || steps[0].Action != "open" {
			t.Errorf("DefaultBrainPlan(%q) = %+v ask=%q want open", text, steps, ask)
		}
	}
	if app := knownAppIn("can you control computer?"); app != "" {
		t.Errorf("bare control matched app %q", app)
	}
}

func TestV64ProviderRouting(t *testing.T) {
	eng := New()
	called := 0
	opts := ProcessOptions{RemoteSelected: true, RemoteChat: func(sys, user string) RemoteResult {
		called++
		return RemoteResult{Reply: "provider answer", Provider: "openrouter", Attempted: true}
	}}
	// General question -> provider, no local open.
	r := eng.Process("can you control computer?", opts)
	if called != 1 || r.Engine != "ai-connect" || len(r.Steps) > 0 {
		t.Fatalf("question routing: called=%d resp=%+v", called, r)
	}
	// Chat -> provider.
	called = 0
	r = eng.Process("hi", opts)
	if called != 1 || r.Engine != "ai-connect" {
		t.Fatalf("chat routing: called=%d resp=%+v", called, r)
	}
	// Explicit imperative -> local, provider NOT called.
	called = 0
	r = eng.Process("close control panel", opts)
	if called != 0 {
		t.Fatalf("close went to provider: %+v", r)
	}
	for _, st := range r.Steps {
		if st.Action == "open" {
			t.Fatalf("close produced open step %+v", st)
		}
	}
	// Orbital brain (no provider): question answered, not opened.
	r = eng.Process("can you control computer?", ProcessOptions{})
	if len(r.Steps) > 0 || r.Reply == "" {
		t.Fatalf("orbital question: %+v", r)
	}
	r = eng.Process("close control panel", ProcessOptions{})
	for _, st := range r.Steps {
		if st.Action == "open" {
			t.Fatalf("orbital close opened: %+v", st)
		}
	}
}
