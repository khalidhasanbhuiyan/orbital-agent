package security

import "testing"

// v7.28.3 user rule: ordinary click/type/open/hotkey/scroll zero
// approval in every mode; only genuinely risky asks.
func TestOrdinaryZeroApprovalAllModes(t *testing.T) {
	policies := []ApprovalPolicy{
		{}, {SafeMode: true}, {AskEveryTime: true},
		{DualCheck: true}, {SafeMode: true, AskEveryTime: true, DualCheck: true},
	}
	ordinary := []struct{ action, target string }{
		{"click", "Downloads folder"}, {"click", "Sign in"},
		{"type", "hello token pin secret"}, {"open", "report.pdf"},
		{"open", `C:\Users\x\Downloads\my report.pdf`},
		{"open", "secret notes.txt"}, {"hotkey", "ctrl+w"},
		{"hotkey", "backspace"}, {"scroll", "down"}, {"open", "unknownapp"},
	}
	for _, pol := range policies {
		for _, o := range ordinary {
			tier, _ := Classify(o.action, o.target)
			if pol.NeedsApproval(o.action, o.target, tier, false, false) {
				t.Errorf("policy %+v: ordinary %s %q tier %d asked approval", pol, o.action, o.target, tier)
			}
		}
	}
	risky := []struct{ action, target string }{
		{"click", "Delete file"}, {"click", "Pay now"}, {"click", "Send message"},
		{"type", "password: hunter2"}, {"open", "evil.exe"}, {"shell", "rm -rf x"},
	}
	for _, r := range risky {
		tier, _ := Classify(r.action, r.target)
		if !(ApprovalPolicy{}).NeedsApproval(r.action, r.target, tier, false, false) {
			t.Errorf("risky %s %q tier %d did not ask", r.action, r.target, tier)
		}
	}
}
