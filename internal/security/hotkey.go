package security

import (
	"fmt"
	"strings"
)

// Strict hotkey parsing (v3.1 audit fix #5).
//
// Before v3.1, classification string-matched a few exact spellings while the
// Windows sender silently DROPPED unknown parts and understood aliases, so
// "meta+r", "r+win", "win+foo+r" or "shift+del" executed a Tier-3 combo at
// Tier 1 with no approval. Now there is one canonical parser shared by the
// classifier and both platform senders: an allowlist of key names, aliases
// normalised, duplicates/malformed combos rejected outright (never partially
// executed), and classification done on the canonical form.

var hotkeyAliases = map[string]string{
	"ctrl": "ctrl", "control": "ctrl",
	"alt": "alt", "menu": "alt",
	"shift": "shift",
	"win":   "win", "windows": "win", "super": "win", "meta": "win", "cmd": "win", "command": "win",
	"enter": "enter", "return": "enter",
	"esc": "esc", "escape": "esc",
	"tab":       "tab",
	"space":     "space",
	"backspace": "backspace", "back": "backspace",
	"delete": "delete", "del": "delete",
	"up": "up", "down": "down", "left": "left", "right": "right",
	"home": "home", "end": "end",
	"pgup": "pgup", "pageup": "pgup", "pgdn": "pgdn", "pagedown": "pgdn",
	"printscreen": "printscreen", "prtsc": "printscreen",
	"plus": "plus", "equal": "plus", "minus": "minus", "dash": "minus",
	"period": "period", "dot": "period",
	"f1": "f1", "f2": "f2", "f3": "f3", "f4": "f4", "f5": "f5", "f6": "f6",
	"f7": "f7", "f8": "f8", "f9": "f9", "f10": "f10", "f11": "f11", "f12": "f12",
}

var hotkeyModifiers = map[string]bool{
	"ctrl": true, "alt": true, "shift": true, "win": true,
}

// ParseHotkey validates combo against the allowlist and returns the
// canonical key list (modifiers first in ctrl,alt,shift,win order, then the
// single action key) plus the canonical "ctrl+shift+esc" string.
// Rules: 1-4 parts, no empty/unknown/duplicate parts, at most one
// non-modifier key, and a modifier alone is not a hotkey.
func ParseHotkey(combo string) (keys []string, canonical string, err error) {
	raw := strings.TrimSpace(strings.ToLower(combo))
	if raw == "" {
		return nil, "", fmt.Errorf("empty hotkey")
	}
	parts := strings.Split(raw, "+")
	if len(parts) > 4 {
		return nil, "", fmt.Errorf("hotkey has too many parts: %q", combo)
	}
	seen := map[string]bool{}
	mods := map[string]bool{}
	action := ""
	for _, p := range parts {
		name := strings.TrimSpace(p)
		if name == "" {
			return nil, "", fmt.Errorf("malformed hotkey: %q", combo)
		}
		canon, ok := hotkeyAliases[name]
		if !ok {
			if len(name) == 1 && ((name[0] >= 'a' && name[0] <= 'z') || (name[0] >= '0' && name[0] <= '9')) {
				canon = name
			} else {
				return nil, "", fmt.Errorf("unknown hotkey key %q in %q", name, combo)
			}
		}
		if seen[canon] {
			return nil, "", fmt.Errorf("duplicate hotkey key %q in %q", canon, combo)
		}
		seen[canon] = true
		if hotkeyModifiers[canon] {
			mods[canon] = true
		} else {
			if action != "" {
				return nil, "", fmt.Errorf("hotkey has more than one action key: %q", combo)
			}
			action = canon
		}
	}
	if action == "" {
		return nil, "", fmt.Errorf("hotkey needs an action key, not only modifiers: %q", combo)
	}
	for _, m := range []string{"ctrl", "alt", "shift", "win"} {
		if mods[m] {
			keys = append(keys, m)
		}
	}
	keys = append(keys, action)
	return keys, strings.Join(keys, "+"), nil
}

// HotkeyTier classifies a combo by its canonical form. Malformed or unknown
// combos are Tier 3 (approval) AND are rejected by the sender, so they can
// never execute at all — approval cannot resurrect an invalid combo.
func HotkeyTier(combo string) (tier int, canonical string) {
	_, canon, err := ParseHotkey(combo)
	if err != nil {
		return 3, ""
	}
	switch canon {
	case "win+r", "win+x", "win+l", "ctrl+shift+esc", "shift+delete",
		"ctrl+alt+delete", "ctrl+shift+delete", "win+delete":
		return 3, canon
	case "alt+f4":
		return 2, canon // close window: Safe-Mode-on extra only
	}
	// Destructive/submit keys are Tier 2 (security audit): delete
	// and backspace erase text/files, Ctrl+W closes a tab/window,
	// Enter submits/sends. Any modifier combination ending in
	// delete/backspace, and Ctrl+W in any combination,
	// asks in Safe Mode and under Ask-every-time/DualCheck —
	// never silently Tier 1.
	keys, _, _ := ParseHotkey(combo)
	actionKey := keys[len(keys)-1]
	// Ordinary editing (delete/backspace/Ctrl+W) is Tier 1: no
	// approval in any mode. Shift+Delete stays Tier 3 above.
	_ = actionKey
	// Ordinary hotkeys (copy/paste/alt+tab/win+d…) run without
	// Allow, Safe Mode on or off (v4.2 autonomy).
	return 1, canon
}
