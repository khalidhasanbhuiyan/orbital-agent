package brain

import "strings"

// IsCloseStep reports whether a plan step closes a window/app.
func IsCloseStep(s PlanStep) bool {
	if s.Action == "close_app" {
		return true
	}
	if s.Action == "window" && strings.EqualFold(strings.TrimSpace(s.Target), "close") {
		return true
	}
	if s.Action == "hotkey" {
		c := strings.ToLower(strings.ReplaceAll(s.Target, " ", ""))
		return c == "alt+f4" || c == "ctrl+w" || c == "cmd+q" || c == "command+q"
	}
	return false
}

// UnsavedWorkRisk detects foreground-title markers that closing may
// lose unsaved work (dirty dot/asterisk, Untitled document). Only
// then does an explicit user close ask specifically.
func UnsavedWorkRisk(activeTitle string) bool {
	t := strings.ToLower(activeTitle)
	if strings.Contains(activeTitle, "•") || strings.HasPrefix(strings.TrimSpace(activeTitle), "*") ||
		strings.Contains(activeTitle, " *") {
		return true
	}
	for _, w := range []string{"untitled", "unsaved", "শিরোনামহীন"} {
		if strings.Contains(t, w) {
			return true
		}
	}
	return false
}
