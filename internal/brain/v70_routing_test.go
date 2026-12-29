package brain

import (
	"strings"
	"testing"
)

// v7.0 routing audit R1/R2/R6: questions and negations never
// execute open/close; explicit imperative + anchored polite do.
func TestV70QuestionNeverCloses(t *testing.T) {
	for _, q := range []string{
		"how do I close notepad?",
		"how to close chrome",
		"can you explain how to close notepad?",
		"explain how to close chrome",
		"what happens if I close chrome?",
		"why should I close notepad?",
		"notepad kivabe bondho korbo?",
		"নোটপ্যাড কীভাবে বন্ধ করব?",
		"is chrome bondho?",
	} {
		if st, ok := CloseCommandStep(q); ok {
			t.Errorf("CloseCommandStep(%q) = %+v, want no step", q, st)
		}
		if steps := Plan(q); len(steps) > 0 {
			t.Errorf("Plan(%q) = %+v, want no action", q, steps)
		}
		steps, _ := DefaultBrainPlan(q)
		for _, st := range steps {
			if st.Action == "close_app" || st.Action == "open" {
				t.Errorf("DefaultBrainPlan(%q) action %+v", q, st)
			}
		}
		if IsExplicitImperative(q) {
			t.Errorf("IsExplicitImperative(%q) = true, want false", q)
		}
	}
}

func TestV70ExplicitCloseStillWorks(t *testing.T) {
	cases := map[string]string{
		"close notepad":                  "notepad",
		"close notepad please":           "notepad",
		"please close chrome":            "chrome",
		"can you close chrome?":          "chrome",
		"could you please close chrome?": "chrome",
		"notepad bondho koro":            "notepad",
		"chrome bondho korte parba?":     "chrome",
		"নোটপ্যাড বন্ধ করো":              "notepad",
		"নোটপ্যাড বন্ধ করতে পারবে?": "notepad",
	}
	for text, want := range cases {
		st, ok := CloseCommandStep(text)
		if !ok || st.Action != "close_app" || st.Target != want {
			t.Errorf("CloseCommandStep(%q) = %+v,%v want close_app %s", text, st, ok, want)
		}
	}
}

func TestV70PoliteOpenAnchored(t *testing.T) {
	for _, q := range []string{
		"can you explain how to open notepad?",
		"can you tell me how to open chrome?",
		"please explain how to open notepad",
		"how do I open notepad?",
		"what does open notepad mean?",
		"can you open the knowledge base?",
	} {
		if st, ok := PoliteRequestStep(q); ok {
			t.Errorf("PoliteRequestStep(%q) = %+v, want no step", q, st)
		}
		if st, ok := BrowserCommandStep(q); ok {
			t.Errorf("BrowserCommandStep(%q) = %+v, want no step", q, st)
		}
	}
	for text, want := range map[string]string{
		"can you open notepad?":         "notepad",
		"could you please open chrome?": "chrome",
		"please open notepad":           "notepad",
		"notepad khulte parba?":         "notepad",
		"নোটপ্যাড খুলতে পারবে?":         "notepad",
	} {
		st, ok := PoliteRequestStep(text)
		if !ok || st.Action != "open" || st.Target != want {
			t.Errorf("PoliteRequestStep(%q) = %+v,%v want open %s", text, st, ok, want)
		}
	}
	// Browser polite still works, explain-how browser does not.
	if st, ok := BrowserCommandStep("can you open browser?"); !ok || st.Target != "browser" {
		t.Errorf("BrowserCommandStep polite = %+v,%v", st, ok)
	}
	if st, ok := BrowserCommandStep("can you explain how to open browser?"); ok {
		t.Errorf("BrowserCommandStep explain = %+v, want none", st)
	}
}

func TestV70NegationNeverExecutes(t *testing.T) {
	for _, q := range []string{
		"don't close chrome",
		"do not close notepad",
		"never close chrome",
		"don't open notepad",
		"can you not open chrome?",
		"chrome bondho koro na",
		"chrome bondho korona",
		"notepad khulo na",
		"ক্রোম বন্ধ করো না",
		"নোটপ্যাড খুলো না",
	} {
		if st, ok := CloseCommandStep(q); ok {
			t.Errorf("CloseCommandStep(%q) = %+v, want none", q, st)
		}
		if st, ok := PoliteRequestStep(q); ok {
			t.Errorf("PoliteRequestStep(%q) = %+v, want none", q, st)
		}
		if steps := Plan(q); len(steps) > 0 {
			t.Errorf("Plan(%q) = %+v, want none", q, steps)
		}
		steps, _ := DefaultBrainPlan(q)
		for _, st := range steps {
			if st.Action == "close_app" || st.Action == "open" {
				t.Errorf("DefaultBrainPlan(%q) action %+v", q, st)
			}
		}
		eng := New()
		r := eng.Process(q, ProcessOptions{})
		for _, st := range r.Steps {
			if st.Action == "close_app" || st.Action == "open" {
				t.Errorf("Process(%q) action %+v reply=%q", q, st, r.Reply)
			}
		}
		if IsExplicitImperative(q) {
			t.Errorf("IsExplicitImperative(%q) = true, want false", q)
		}
	}
}

// R3: substring app names inside other words never match.
func TestV70AppWordBoundary(t *testing.T) {
	for _, q := range []string{
		"password", "knowledge", "restore my files", "email address",
		"close password manager", "close knowledge base",
	} {
		if app := knownAppIn(q); app == "word" || app == "edge" || app == "store" || app == "mail" {
			t.Errorf("knownAppIn(%q) = %q, substring false positive", q, app)
		}
		if app := obSlotApp(q); app == "word" || app == "edge" || app == "store" || app == "mail" {
			t.Errorf("obSlotApp(%q) = %q, substring false positive", q, app)
		}
	}
	if app := knownAppIn("close word"); app != "word" {
		t.Errorf("knownAppIn(close word) = %q", app)
	}
	if app := knownAppIn("open microsoft edge"); app != "edge" {
		t.Errorf("knownAppIn(edge) = %q", app)
	}
	if app := obSlotApp("word kholo"); app != "word" {
		t.Errorf("obSlotApp(word kholo) = %q", app)
	}
	if app := knownAppIn("close control panel."); app != "control panel" {
		t.Errorf("knownAppIn(control panel.) = %q", app)
	}
	if st, ok := BrowserCommandStep("open knowledge base"); ok && st.Target == "edge" {
		t.Errorf("knowledge opened edge: %+v", st)
	}
}

// R5: shutdown/restart/turn off/undo are explicit imperatives
// (route local; approval tiers still apply downstream).
func TestV70ExplicitImperativePowerUndo(t *testing.T) {
	for _, q := range []string{
		"shutdown", "shutdown pc", "pc shutdown koro", "restart laptop",
		"turn off wifi", "turn off the laptop", "shut down pc", "undo",
		"undo that", "can you restart the laptop?", "please shutdown",
	} {
		if !IsExplicitImperative(q) {
			t.Errorf("IsExplicitImperative(%q) = false, want true", q)
		}
	}
	for _, q := range []string{
		"how do I shutdown the pc?", "can you explain how to restart?",
		"don't shutdown", "what is undo?",
	} {
		if IsExplicitImperative(q) {
			t.Errorf("IsExplicitImperative(%q) = true, want false", q)
		}
	}
	// Remote-selected: shutdown must not be sent to provider as chat.
	eng := New()
	called := 0
	opts := ProcessOptions{RemoteSelected: true, RemoteChat: func(sys, user string) RemoteResult {
		called++
		return RemoteResult{Reply: "provider", Provider: "openrouter", Attempted: true}
	}}
	_ = eng.Process("shutdown pc", opts)
	if called != 0 {
		t.Fatalf("shutdown routed to provider %d times", called)
	}
}

// B3 (brain side): provider error respects reply language.
func TestV70ProviderErrorLanguage(t *testing.T) {
	eng := New()
	opts := ProcessOptions{Language: "en", RemoteSelected: true,
		RemoteChat: func(sys, user string) RemoteResult {
			return RemoteResult{Provider: "OpenRouter", Attempted: true,
				ErrEN: "OpenRouter is out of credits.", ErrBN: "OpenRouter-এ ক্রেডিট শেষ।"}
		}}
	r := eng.Process("what is the capital of France?", opts)
	if strings.Contains(r.Reply, "ক্রেডিট") || !strings.Contains(r.Reply, "credits") {
		t.Fatalf("EN reply must be English: %q", r.Reply)
	}
	opts.Language = "bn"
	r = eng.Process("france er rajdhani ki?", opts)
	if !strings.Contains(r.Reply, "ক্রেডিট") {
		t.Fatalf("BN reply must be Bangla: %q", r.Reply)
	}
}
