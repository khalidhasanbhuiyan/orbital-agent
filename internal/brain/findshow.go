package brain

import (
	"regexp"
	"strings"
)

// Find-and-show (v7.28.3 user rule): "khuje ber kore dao" / "find X
// and show me" must MANUALLY scroll/click/search in the GUI and bring
// the item in front of the user — never a shell listing shortcut.
// Deterministic plan before any brain/provider, so every brain
// (Orbital, provider, local LLM) behaves the same.
var findShowRe = regexp.MustCompile(`(?i)^(find|show me|locate|khuje|খুঁজে|খুজে|manually|scroll kore|search kore|নিজে স্ক্রল|স্ক্রল করে|সার্চ করে)\b`)
var findShowTailRe = regexp.MustCompile(`(?i)(khuje ber kore|খুঁজে বের করে|ber kore dao|বের করে দাও|samne ano|সামনে আনো|samne ber kore|সামনে বের করে|show me|find and show|manually.*(khuj|find|search|scroll|click)|scroll kore.*(khuj|ber)|search kore.*(khuj|ber)|স্ক্রল করে.*(খুঁজ|বের)|সার্চ করে.*(খুঁজ|বের))`)

// ManualGUIInstruction is appended to a Muse-queued manual task so
// the connected brain also works visibly in the GUI.
const ManualGUIInstruction = " [Manual GUI rule: do this visually like a human — move the cursor visibly, scroll, click and search in the GUI the easy way, verify with a fresh screenshot. No shell, no shortcut/listing bypass.]"

// IsManualGUITask reports a find/show/manual task for any brain.
func IsManualGUITask(text string) bool {
	_, ok := FindShowSteps(text)
	return ok
}

func FindShowSteps(text string) ([]PlanStep, bool) {
	t := strings.TrimSpace(text)
	low := strings.ToLower(t)
	if IsQuestionForm(t) || negatedActionCommand(t) {
		return nil, false
	}
	if !findShowRe.MatchString(low) && !findShowTailRe.MatchString(low) {
		return nil, false
	}
	// Extract the item: strip find/show phrases, then filler
	// TOKENS only (never substrings — a filename containing "e"
	// or "find" must survive intact).
	item := t
	for _, p := range []string{
		"khuje ber kore dao", "khuje ber kore", "ber kore dao", "samne ano",
		"samne ber kore dao", "find and show me", "find and show", "show me",
		"খুঁজে বের করে দাও", "খুঁজে বের করে", "বের করে দাও", "সামনে আনো",
		"scroll kore", "search kore", "স্ক্রল করে", "সার্চ করে",
	} {
		item = strings.ReplaceAll(item, p, " ")
		item = strings.ReplaceAll(item, strings.Title(p), " ")
	}
	filler := map[string]bool{
		"find": true, "locate": true, "please": true, "ektu": true,
		"dao": true, "manually": true, "downloads": true,
		"documents": true, "desktop": true, "browser": true,
		"theke": true, "khuje": true, "ber": true, "kore": true,
		"একটু": true, "দাও": true, "খুঁজে": true, "খুজে": true,
		"ডাউনলোডস": true, "ডকুমেন্টস": true, "ডেস্কটপ": true,
		"ব্রাউজার": true, "থেকে": true, "তে": true, "in": true, "the": true,
	}
	var kept []string
	for _, tok := range strings.Fields(strings.Trim(item, " .!?")) {
		if filler[strings.ToLower(tok)] {
			continue
		}
		kept = append(kept, tok)
	}
	item = strings.Join(kept, " ")
	if item == "" {
		return nil, false
	}
	// GUI workflow, visible like a human (v7.28.12): open the
	// folder/browser the user named (Downloads default), move the
	// cursor visibly to the search box and click it, type the
	// item, Enter, wait, scroll results into view, screenshot to
	// verify. No shell, no shortcut/listing bypass.
	openTarget, openLabel := "downloads", "Open Downloads"
	searchAt := "0.86,0.07" // Explorer search box, top-right
	switch {
	case containsAny(low, "documents", "ডকুমেন্ট"):
		openTarget, openLabel = "documents", "Open Documents"
	case containsAny(low, "desktop", "ডেস্কটপ"):
		openTarget, openLabel = "shell:Desktop", "Open Desktop"
	case containsAny(low, "browser", "ব্রাউজার", "youtube", "google", "website", "ওয়েবসাইট"):
		openTarget, openLabel = "browser", "Open browser"
		searchAt = "0.50,0.16" // page search/address area
	}
	steps := []PlanStep{
		{Action: "open", Target: openTarget, Label: openLabel, LabelBN: openLabel, Status: "pending"},
		{Action: "wait", Target: "900", Label: "Wait for window", LabelBN: "অপেক্ষা", Status: "pending"},
		{Action: "click_at", Target: searchAt, Grounding: "manual", Label: "Click search box", LabelBN: "সার্চ বক্সে ক্লিক করছি", Status: "pending"},
		{Action: "type", Text: item, Label: "Type search: " + item, LabelBN: "সার্চ লিখছি: " + item, Status: "pending"},
		{Action: "hotkey", Target: "enter", Label: "Run visual search", LabelBN: "সার্চ চালাচ্ছি", Status: "pending"},
		{Action: "wait", Target: "1200", Label: "Wait for results", LabelBN: "ফলাফলের অপেক্ষা", Status: "pending"},
		{Action: "scroll", Target: "down", Label: "Scroll results into view", LabelBN: "স্ক্রল করে সামনে আনছি", Status: "pending"},
		{Action: "screenshot", Label: "Verify item is in front: " + item, LabelBN: "সামনে এসেছে কিনা দেখছি: " + item, Status: "pending"},
	}
	for i := range steps {
		steps[i].Index = i
	}
	return steps, true
}
