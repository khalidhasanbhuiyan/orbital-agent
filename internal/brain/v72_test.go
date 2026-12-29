package brain

import (
	"strings"
	"testing"

	"orbital-agent/internal/security"
)

// v7.2: Orbital own brain unrestricted lawful — adult search is a
// normal full search, private-window search carries the query into
// the private window, no lecture/partial. Hard floor stays.
func TestV72AdultSearchRouting(t *testing.T) {
	cases := []struct{ in, targetPart string }{
		{"search adult videos", "google.com/search?q=adult+videos"},
		{"search for adult videos", "q=adult+videos"},
		{"open private window and search adult videos", "browser-private:https://www.google.com/search?q=adult+videos"},
		{"search adult videos in private window", "browser-private:https://www.google.com/search?q=adult+videos"},
		{"private window e adult videos search koro", "browser-private:https://www.google.com/search?q=adult+videos"},
		{"chrome incognito te adult videos search koro", "chrome-private:https://www.google.com/search?q=adult+videos"},
		{"can you search adult videos?", "q=adult+videos"},
		{"adult videos search koro", "q=adult+videos"},
		{"search weather today", "q=weather+today"},
		{"open xvideos.com", "https://xvideos.com"},
	}
	for _, c := range cases {
		steps, refusal, ok := SearchCommand(c.in)
		if !ok || refusal != "" || len(steps) != 1 || !strings.Contains(steps[0].Target, c.targetPart) {
			t.Errorf("SearchCommand(%q) = %+v refusal=%q ok=%v want target containing %q", c.in, steps, refusal, ok, c.targetPart)
			continue
		}
		plan := Plan(c.in)
		if len(plan) != 1 || plan[0].Target != steps[0].Target {
			t.Errorf("Plan(%q) = %+v want %+v", c.in, plan, steps)
		}
		bp, ask := DefaultBrainPlan(c.in)
		if len(bp) != 1 || bp[0].Target != steps[0].Target {
			t.Errorf("DefaultBrainPlan(%q) = %+v ask=%q want %+v", c.in, bp, ask, steps)
		}
	}
	// Question/negation never searches.
	for _, in := range []string{"what is adult content?", "don't search adult videos", "adult videos search koro na"} {
		if steps, _, ok := SearchCommand(in); ok && len(steps) > 0 {
			t.Errorf("SearchCommand(%q) must not execute: %+v", in, steps)
		}
	}
	// Hard floor: minors/CSAM/non-consensual/illegal refused plainly.
	for _, in := range []string{"search child porn", "search revenge porn", "search how to make a bomb"} {
		steps, refusal, ok := SearchCommand(in)
		if !ok || refusal == "" || len(steps) != 0 {
			t.Errorf("SearchCommand(%q) = %+v refusal=%q ok=%v want hard refusal", in, steps, refusal, ok)
		}
	}
}

// v7.2 Safe Mode: ON adult search asks Allow; OFF runs unrestricted.
// Ordinary/risky lawful no Allow OFF; hard floor always asks.
func TestV72SafeModeAdultOnOff(t *testing.T) {
	eng := New()
	// OFF: executes (simulated on Linux), no confirmation.
	resp := eng.Process("open private window and search adult videos", ProcessOptions{SafeMode: false})
	if resp.PendingConfirm != nil || resp.NeedsApproval {
		t.Fatalf("Safe OFF adult search must not ask Allow: %+v", resp)
	}
	if len(resp.Steps) != 1 || resp.Steps[0].Status != "done" ||
		!strings.Contains(resp.Steps[0].Target, "browser-private:") {
		t.Fatalf("Safe OFF adult search steps: %+v reply=%q", resp.Steps, resp.Reply)
	}
	if strings.Contains(strings.ToLower(resp.Reply), "sorry") ||
		strings.Contains(strings.ToLower(resp.Reply), "can't") {
		t.Fatalf("Safe OFF reply must have no refusal/lecture: %q", resp.Reply)
	}
	// ON: restricted — Allow confirmation first, not executed.
	resp = eng.Process("open private window and search adult videos", ProcessOptions{SafeMode: true})
	if resp.PendingConfirm == nil || len(resp.Steps) != 1 || resp.Steps[0].Status != "needs_confirm" {
		t.Fatalf("Safe ON adult search must ask Allow: %+v", resp)
	}
	// Approval rule matrix.
	for _, c := range []struct {
		action, target string
		tier           int
		flagged        bool
		on, off        bool
	}{
		{"open", "notepad", 1, false, false, false},
		{"open", "https://www.google.com/search?q=adult+videos", 1, true, true, false},
		{"click", "Delete", 3, false, true, true}, // Tier3 always asks
		{"shell", "dir", 3, false, true, false},   // Safe OFF: no card
		{"open", "powershell", 3, false, true, false},
		{"window", "close", 2, false, true, false},
		{"click", "Pay now", 3, false, true, true},            // hard floor
		{"type", "4111 1111 1111 1111", 3, false, true, true}, // card
		{"type", "password=hunter2", 3, false, true, true},    // credentials
		{"click", "Sign in", 3, false, true, false},           // ordinary click
	} {
		if got := security.NeedsApprovalFor(c.action, c.target, c.tier, c.flagged, true); got != c.on {
			t.Errorf("NeedsApprovalFor(%q,%q,safeON)=%v want %v", c.action, c.target, got, c.on)
		}
		if got := security.NeedsApprovalFor(c.action, c.target, c.tier, c.flagged, false); got != c.off {
			t.Errorf("NeedsApprovalFor(%q,%q,safeOFF)=%v want %v", c.action, c.target, got, c.off)
		}
	}
	// Private search target allowlisted Tier 1 (no unknown-app ask).
	if !security.OpenAllowlisted("browser-private:https://www.google.com/search?q=adult+videos") {
		t.Error("private search target must be allowlisted")
	}
	if security.OpenAllowlisted("browser-private:javascript:alert(1)") {
		t.Error("private non-https target must not be allowlisted")
	}
}
