package security

import "testing"

// Audit #5 regression: alias/reordered/padded spellings of dangerous combos
// must classify at the same tier as the canonical spelling, and malformed
// combos must be Tier 3 + unparseable (sender rejects them).
func TestHotkeyAliasBypassesClosed(t *testing.T) {
	tier3 := []string{
		"win+r", "meta+r", "super+r", "windows+r", "r+win", "WIN + R",
		"win+ x", "ctrl+shift+escape", "escape+shift+ctrl", "shift+del",
		"del+shift", "ctrl+alt+del", "win+l",
	}
	for _, c := range tier3 {
		if tier, _ := Classify("hotkey", c); tier != 3 {
			t.Errorf("Classify(hotkey,%q)=%d want 3", c, tier)
		}
	}
	// Close and destructive/submit keys = Tier 2 (security audit:
	// delete/backspace/ctrl+w/enter raised from Tier 1).
	tier2 := []string{"alt+f4", "f4+alt"}
	for _, c := range tier2 {
		if tier, _ := Classify("hotkey", c); tier != 2 {
			t.Errorf("Classify(hotkey,%q)=%d want 2", c, tier)
		}
	}
	for _, c := range []string{"ctrl+c", "win+d", "meta+d", "alt+tab", "ctrl+v", "delete", "backspace", "ctrl+w", "ctrl+delete"} {
		if tier, _ := Classify("hotkey", c); tier != 1 {
			t.Errorf("ordinary %q tier=%d want 1 (no Allow)", c, tier)
		}
	}
}

func TestHotkeyMalformedRejected(t *testing.T) {
	bad := []string{
		"", "win+foo+r", "win++r", "+win+r", "win+r+", "ctrl+ctrl+c",
		"ctrl+shift", "win", "ctrl+a+b", "ctrl+shift+alt+win+r",
		"ctrl+;", "banana", "ctrl+banana", "shift+shift+delete",
	}
	for _, c := range bad {
		if _, _, err := ParseHotkey(c); err == nil {
			t.Errorf("ParseHotkey(%q) must fail", c)
		}
		if tier, canon := HotkeyTier(c); tier != 3 || canon != "" {
			t.Errorf("HotkeyTier(%q)=(%d,%q) want (3,\"\")", c, tier, canon)
		}
	}
}

func TestParseHotkeyCanonical(t *testing.T) {
	keys, canon, err := ParseHotkey("escape+shift+control")
	if err != nil || canon != "ctrl+shift+esc" || len(keys) != 3 {
		t.Fatalf("got %v %q %v", keys, canon, err)
	}
	if _, canon, _ := ParseHotkey("c+ctrl"); canon != "ctrl+c" {
		t.Fatalf("canon=%q want ctrl+c", canon)
	}
}
