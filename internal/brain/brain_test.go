package brain

import "testing"

func TestLanguageDetection(t *testing.T) {
	if got := DetectLanguage("নোটপ্যাড খোলো", "en"); got != "bn" {
		t.Fatalf("expected bn for Bangla script, got %s", got)
	}
	if got := DetectLanguage("screenshot nao", "en"); got != "bn" {
		t.Fatalf("expected bn for Banglish, got %s", got)
	}
	if got := DetectLanguage("open calculator", "en"); got != "en" {
		t.Fatalf("expected en, got %s", got)
	}
}

func TestMultiStepPlanner(t *testing.T) {
	steps := Plan("open notepad and type Hello Orbital")
	if len(steps) != 2 {
		t.Fatalf("expected 2 steps, got %d (%+v)", len(steps), steps)
	}
	if steps[0].Action != "open" || steps[0].Target != "notepad" {
		t.Fatalf("unexpected first step: %+v", steps[0])
	}
	if steps[1].Action != "type" || steps[1].Text != "Hello Orbital" {
		t.Fatalf("unexpected second step: %+v", steps[1])
	}
}

func TestBanglaPlanningAndSafeMode(t *testing.T) {
	steps := Plan("নোটপ্যাড খোলো এবং স্ক্রিনশট নাও")
	if len(steps) != 2 {
		t.Fatalf("expected 2 Bangla steps, got %d (%+v)", len(steps), steps)
	}
	if steps[0].Action != "open" || steps[1].Action != "screenshot" {
		t.Fatalf("unexpected Bangla steps: %+v", steps)
	}

	eng := New()
	resp := eng.Process("lock laptop", ProcessOptions{Language: "en", SafeMode: true})
	if resp.PendingConfirm == nil {
		t.Fatalf("expected Safe Mode confirmation for lock laptop, got %+v", resp)
	}
}

func TestBuiltinMath(t *testing.T) {
	eng := New()
	resp := eng.Process("what is 12 * 8", ProcessOptions{Language: "en", SafeMode: true})
	if resp.Reply != "The answer is 96." {
		t.Fatalf("unexpected math reply: %q", resp.Reply)
	}
}

func TestTier3AlwaysPending(t *testing.T) {
	eng := New()
	// v7.2 Safe Mode rule: ON restricted (shell asks Allow),
	// OFF unrestricted Tier1-2; Tier3 shell/admin always asks.
	resp := eng.Process("run command dir", ProcessOptions{Language: "en", SafeMode: true})
	if resp.PendingConfirm == nil {
		t.Fatalf("Safe ON shell must need approval, got %+v", resp)
	}
	resp = eng.Process("open powershell", ProcessOptions{Language: "en", SafeMode: true})
	if resp.PendingConfirm == nil {
		t.Fatalf("Safe ON open powershell must need approval, got %+v", resp)
	}
	resp = eng.Process("open powershell", ProcessOptions{Language: "en", SafeMode: false})
	if resp.PendingConfirm != nil {
		t.Fatalf("Safe OFF must not ask permission, got %+v", resp)
	}
}

// Audit #7: guide mode voice/chat commands describe only — no execution, no
// approval created — and ExecuteStep refuses if guide was switched on after
// an approval was created.
func TestGuideModeNeverExecutes(t *testing.T) {
	eng := New()
	resp := eng.Process("open notepad and type hello", ProcessOptions{
		Language: "en", SafeMode: false, GuideMode: true,
	})
	if resp.PendingConfirm != nil {
		t.Fatal("guide mode must not create a pending approval")
	}
	if len(resp.Steps) == 0 {
		t.Fatal("guide mode should still describe the plan steps")
	}
	for _, st := range resp.Steps {
		if st.Status != "guide" {
			t.Fatalf("step %q status=%q want guide (not executed)", st.Action, st.Status)
		}
	}
	res := eng.ExecuteStep(PlanStep{Action: "open", Target: "notepad"}, "en", true)
	if res.OK {
		t.Fatal("ExecuteStep in guide mode must refuse")
	}
}

func TestNegationAndVerbFirst(t *testing.T) {
	if steps := Plan("don't open notepad"); len(steps) != 0 {
		t.Fatalf("negation must not plan: %+v", steps)
	}
	if steps := Plan("নোটপ্যাড খুলো না"); len(steps) != 0 {
		t.Fatalf("bangla negation must not plan: %+v", steps)
	}
	if steps := Plan("please open notepad"); len(steps) != 1 || steps[0].Action != "open" {
		t.Fatalf("verb-first please: %+v", steps)
	}
}
