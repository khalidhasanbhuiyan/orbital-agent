package system

import (
	"fmt"
	"strings"
	"time"
	"unicode"
)

// Paste-based typing (v7.21): Bangla/mixed text with conjuncts
// (juktakkhor) types reliably by clipboard paste where synthetic
// keystrokes drop or reorder characters. Rules (Safin design):
// verify focus first, never paste into a password field, always
// restore the previous clipboard (even on failure).

type PasteFocus struct {
	App        string // foreground app/window title
	IsPassword bool   // focused element is a secure/password field
	IsOrbital  bool   // focus is Orbital itself
}

type PasteDeps struct {
	Focus       func() PasteFocus
	GetClip     func() string
	SetClip     func(string) error
	SendPaste   func() error // Ctrl+V / Cmd+V
	Wait        func(time.Duration)
	TargetLabel string // notepad|browser|docs|word|other (for messages/tests)
}

// ClassifyPasteTarget names the typing target family from its title.
func ClassifyPasteTarget(title string) string {
	t := strings.ToLower(title)
	switch {
	case strings.Contains(t, "notepad") || strings.Contains(t, "textedit"):
		return "notepad"
	case strings.Contains(t, "google docs") || strings.Contains(t, "docs.google"):
		return "docs"
	case strings.Contains(t, "word") || strings.Contains(t, ".docx"):
		return "word"
	case strings.Contains(t, "chrome") || strings.Contains(t, "safari") ||
		strings.Contains(t, "edge") || strings.Contains(t, "firefox") ||
		strings.Contains(t, "brave") || strings.Contains(t, "arc"):
		return "browser"
	default:
		return "other"
	}
}

// NeedsPasteTyping: non-ASCII (Bangla, conjuncts, emoji) or long
// text goes by paste; short plain ASCII can use keystrokes.
func NeedsPasteTyping(text string) bool {
	if len([]rune(text)) > 120 {
		return true
	}
	for _, r := range text {
		if r > unicode.MaxASCII {
			return true
		}
	}
	return false
}

// PasteTypeText runs the verified paste sequence. Stage is named in
// every failure so the user sees where it stopped.
func PasteTypeText(deps PasteDeps, text string) ActionResult {
	wait := deps.Wait
	if wait == nil {
		wait = time.Sleep
	}
	focus := deps.Focus()
	if focus.IsOrbital {
		return ActionResult{OK: false, Action: "type",
			Message:   "Typing would go into Orbital itself (stage: focus). Click the target window first, then ask again.",
			MessageBN: "টাইপ অরবিটালেই যাবে। আগে টার্গেট উইন্ডোতে ক্লিক করুন, তারপর আবার বলুন।"}
	}
	if focus.IsPassword {
		return ActionResult{OK: false, Action: "type",
			Message:   "Not pasting into a password field (stage: focus). Type it yourself for safety.",
			MessageBN: "পাসওয়ার্ডের ঘরে পেস্ট করা হবে না। নিরাপত্তার জন্য নিজে টাইপ করুন।"}
	}
	old := deps.GetClip()
	restore := func() { _ = deps.SetClip(old) }
	if err := deps.SetClip(text); err != nil {
		restore()
		return ActionResult{OK: false, Action: "type",
			Message:   "Clipboard unavailable (stage: clipboard). Previous clipboard restored.",
			MessageBN: "ক্লিপবোর্ড পাওয়া যায়নি। আগের ক্লিপবোর্ড ফিরিয়ে দেওয়া হয়েছে।"}
	}
	if got := deps.GetClip(); got != text {
		restore()
		return ActionResult{OK: false, Action: "type",
			Message:   "Clipboard did not verify (stage: clipboard). Previous clipboard restored.",
			MessageBN: "ক্লিপবোর্ড নিশ্চিত হয়নি। আগের ক্লিপবোর্ড ফিরিয়ে দেওয়া হয়েছে।"}
	}
	// Focus must not have moved between check and paste.
	if again := deps.Focus(); again.App != focus.App || again.IsPassword || again.IsOrbital {
		restore()
		return ActionResult{OK: false, Action: "type",
			Message:   "Focus changed before paste (stage: focus). Nothing pasted; previous clipboard restored.",
			MessageBN: "পেস্টের আগে ফোকাস বদলে গেছে। কিছু পেস্ট হয়নি; আগের ক্লিপবোর্ড ফিরিয়ে দেওয়া হয়েছে।"}
	}
	if err := deps.SendPaste(); err != nil {
		restore()
		return ActionResult{OK: false, Action: "type",
			Message:   "Paste blocked (stage: paste) — grant Accessibility permission. Previous clipboard restored.",
			MessageBN: "পেস্ট আটকে গেছে — Accessibility অনুমতি দিন। আগের ক্লিপবোর্ড ফিরিয়ে দেওয়া হয়েছে।"}
	}
	wait(450 * time.Millisecond) // >=400ms: target must consume paste before restore // let the target consume the paste
	restore()
	return ActionResult{OK: true, Action: "type",
		Message:   fmt.Sprintf("Typed %d characters.", len([]rune(text))),
		MessageBN: fmt.Sprintf("%d টি অক্ষর টাইপ করা হয়েছে।", len([]rune(text)))}
}
