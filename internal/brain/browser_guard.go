package brain

import "strings"

// v6.5 photo bug: Muse brain Ready, "open private window in
// browser" and "open browser" both -> "Opened ms-settings:defaultapps".
// Root: deepMatch token overlap — clause token "browser" hit the
// "Set Default Browser" knowledge entry (alias+title = raw 4) and the
// open verb satisfied the paraphrase threshold, so a settings page
// beat the plain app-open action intent.
//
// Guards here are deterministic and run BEFORE deepMatch/NB/knowledge:
//   - explicit open-browser action -> default browser app
//   - private/incognito window -> browser private mode
//   - ms-settings:defaultapps ONLY for explicit default browser/apps
//     settings change ("set default browser", "default app bodlao")

var browserWords = []string{"browser", "browsr", "brouser", "brower", "brauzar", "ব্রাউজার"}
var privateWords = []string{"private", "privet", "privte", "incognito", "incognitto", "inprivate", "প্রাইভেট", "ইনকগনিটো", "গোপন"}
var namedBrowsers = []string{"chrome", "edge", "firefox", "brave", "ক্রোম", "এজ", "ফায়ারফক্স", "ব্রেভ"}

func namedBrowserIn(text string) string {
	// Word-boundary: "edge" in "knowledge" is not a browser (R3).
	for i, n := range namedBrowsers {
		if containsPhraseTokens(text, n) || (!isASCII(n) && strings.Contains(text, n)) {
			return []string{"chrome", "edge", "firefox", "brave", "chrome", "edge", "firefox", "brave"}[i]
		}
	}
	return ""
}

func isASCII(s string) bool {
	for _, r := range s {
		if r > 127 {
			return false
		}
	}
	return true
}

func anyWordIn(text string, words []string) bool {
	for _, w := range words {
		if isASCII(w) {
			if containsPhraseTokens(text, w) {
				return true
			}
		} else if strings.Contains(text, w) {
			return true
		}
	}
	return false
}

// ExplicitDefaultAppsIntent: user explicitly wants to change the
// default browser/apps setting — the ONLY route to defaultapps.
func ExplicitDefaultAppsIntent(text string) bool {
	hasDefault := containsPhraseTokens(text, "default") || containsPhraseTokens(text, "difolt") ||
		strings.Contains(text, "ডিফল্ট")
	if !hasDefault {
		return false
	}
	change := anyWordIn(text, []string{"set", "change", "bodlao", "bodle", "bodlano", "settings", "setting", "pick", "choose", "select", "make", "koro", "korbo", "বদলাও", "বদলে", "সেটিংস", "ঠিক কর", "নির্বাচন"})
	subject := anyWordIn(text, browserWords) || hasWord(text, "app", "apps", "pdf") ||
		strings.Contains(text, "অ্যাপ")
	return change && subject
}

func openVerbPresent(text string) bool {
	if hasWord(text, "open", "launch", "start", "kholo", "khulo", "khule", "chalu", "ano", "dekhao") {
		return true
	}
	return strings.Contains(text, "খোলো") || strings.Contains(text, "খুলে") ||
		strings.Contains(text, "খুলুন") || strings.Contains(text, "চালু") ||
		strings.Contains(text, "ওপেন")
}

// BrowserCommandStep: deterministic browser action intent.
// ok=false for questions/negations/default-apps settings requests
// (those route elsewhere) and for non-browser text.
func BrowserCommandStep(text string) (PlanStep, bool) {
	if isNegated(strings.ToLower(text)) || closeVerbPresent(text) {
		return PlanStep{}, false
	}
	if IsQuestionForm(text) && !politeAnchoredOpen(text) {
		// Only anchored polite "can you open browser?" falls
		// through; "can you explain how to open browser?" never
		// opens (v7.0 R2).
		return PlanStep{}, false
	}
	if ExplicitDefaultAppsIntent(text) {
		return PlanStep{Action: "open", Target: "ms-settings:defaultapps",
			Label: "Open Default apps settings", LabelBN: "ডিফল্ট অ্যাপস সেটিংস খোলা", Status: "pending"}, true
	}
	isPrivate := anyWordIn(text, privateWords)
	hasBrowser := anyWordIn(text, browserWords)
	named := namedBrowserIn(text)
	if isPrivate && (hasBrowser || named != "" || hasWord(text, "window", "tab", "উইন্ডো")) {
		target := "browser-private"
		label := "Open private window in browser"
		if named != "" {
			target = named + "-private"
			label = "Open private window in " + named
		}
		return PlanStep{Action: "open", Target: target, Label: label,
			LabelBN: "ব্রাউজারে প্রাইভেট উইন্ডো খোলা", Status: "pending"}, true
	}
	if hasBrowser && openVerbPresent(text) {
		// Action intent beats knowledge/settings: plain browser open
		// is the default browser app, never a settings page.
		return PlanStep{Action: "open", Target: "browser", Label: "Open browser",
			LabelBN: "ব্রাউজার খোলা", Status: "pending"}, true
	}
	if named != "" && openVerbPresent(text) && !strings.Contains(strings.ToLower(text), "settings") {
		return PlanStep{Action: "open", Target: named, Label: "Open " + named,
			LabelBN: named + " খোলা", Status: "pending"}, true
	}
	return PlanStep{}, false
}
