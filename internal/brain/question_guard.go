package brain

import "strings"

// v6.4 photo bug: brain=OpenRouter, "can you control computer?" ->
// "Opened control.exe"; "close control panel" -> opened it again.
// Root: deepMatch exact-alias ("control panel") fired regardless of
// verb/question form, NB intent guessed control_panel from the word
// "control", and local planning ran before the selected provider.
//
// Guards here are deterministic and run BEFORE deepMatch/NB/provider
// routing, in EN / Bangla script / roman Bangla:
//   - question form never executes an open/action (how/what/why/can
//     you ...?) — it is answered (provider if selected, else local
//     knowledge/chat), except a polite explicit request naming a
//     known app ("can you open notepad?") and read-only questions
//     (battery/time/date).
//   - close/bondho verb closes the named app/window, never opens.
//   - "control" alone is a verb, never Control Panel.
//
// v7.0 routing audit: operator precedence in CloseCommandStep let
// ANY question containing close/bondho/বন্ধ close the app; polite
// open matched explain/how questions; negation was checked after
// the close step; app names matched as substrings ("word" in
// "password"). All guards below are anchored / word-boundary and
// negation is checked first.

func normWords(text string) []string {
	low := strings.ToLower(strings.TrimSpace(text))
	low = strings.TrimRight(low, "।.!?,")
	return strings.Fields(low)
}

// cleanTokens: lowercased words with surrounding punctuation
// stripped, for word-boundary (never substring) matching.
func cleanTokens(text string) []string {
	var out []string
	for _, w := range strings.Fields(strings.ToLower(strings.TrimSpace(text))) {
		w = strings.Trim(w, "?.!,()\"'“”‘’।:;")
		if w != "" {
			out = append(out, w)
		}
	}
	return out
}

func hasWord(text string, words ...string) bool {
	set := map[string]bool{}
	for _, w := range cleanTokens(text) {
		set[w] = true
	}
	for _, w := range words {
		if set[w] {
			return true
		}
	}
	return false
}

// containsPhraseTokens: phrase appears as a whole token sequence
// ("word" does not match "password", "edge" not "knowledge").
func containsPhraseTokens(text, phrase string) bool {
	toks, want := cleanTokens(text), cleanTokens(phrase)
	if len(want) == 0 || len(want) > len(toks) {
		return false
	}
	for i := 0; i+len(want) <= len(toks); i++ {
		ok := true
		for j := range want {
			if toks[i+j] != want[j] {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// isExplainHow: explain/how-to requests are questions to answer,
// never actions to execute ("explain how to open notepad").
// v7.22 gate fix: bare "how" only counts anchored (start, or after
// explain/tell/show me) — "find how to fix wifi online" is a search
// command, not a question. kivabe/কীভাবে stay anywhere (chat guard).
func isExplainHow(text string) bool {
	if hasWord(text, "explain", "explaining", "kivabe", "kibhabe") {
		return true
	}
	toks := cleanTokens(text)
	if len(toks) > 0 && toks[0] == "how" {
		return true
	}
	for _, p := range []string{"tell me how", "show me how", "bolte paro kivabe"} {
		if containsPhraseTokens(text, p) {
			return true
		}
	}
	return strings.Contains(text, "কীভাবে") || strings.Contains(text, "কিভাবে")
}

// bareRefusal: a short refusal with no named app is a negation even
// without an open/close verb ("no, don't do it", "na koro na",
// "thak", "lagbe na"). v7.22 gate fix: previously mode=confirm
// opened CapCut on "no, don't do it".
func bareRefusal(text string) bool {
	toks := cleanTokens(text)
	if len(toks) == 0 || len(toks) > 6 || knownAppIn(text) != "" {
		return false
	}
	joined := strings.Join(toks, " ")
	switch joined {
	case "no", "nope", "na", "thak", "thakuk", "lagbe na", "dorkar nai",
		"na koro na", "koro na", "korona", "না", "থাক", "করো না", "লাগবে না":
		return true
	}
	for _, p := range []string{"don't do it", "dont do it", "do not do it",
		"don't do that", "dont do that", "do not do that", "na thak",
		"thak lagbe na", "ekhon na", "not now"} {
		if containsPhraseTokens(text, p) {
			return true
		}
	}
	return false
}

// chattyV5Intents: real Brain v5 labels that mean chat/question,
// enumerated from the shipped 204-label model (chatReplies keys +
// question/greeting labels). v7.22 gate fix: the old list
// (clarify/chat*/greeting*/opinion/general_qa/knowledge) matched
// zero real predictions. yes_reply/ok_ack excluded: confirmations
// must still execute the discussed task.
var chattyV5Intents = map[string]bool{
	"clarify": true, "greeting": true, "negation_noop": true,
	"no_reply": true, "general_question": true, "concept_question": true,
	"capability_question": true, "about_pc": true, "help": true,
	"how_are_you": true, "who_are_you": true, "your_name": true,
	"who_made_you": true, "are_you_ai": true, "thanks": true,
	"bye": true, "good_morning": true, "good_night": true,
	"joke": true, "motivation": true, "user_sad": true,
	"user_happy": true, "user_tired": true, "bored": true,
	"compliment": true, "sorry_apology": true, "age_question": true,
	"where_from": true, "language_question": true,
	"weather_question": true, "news_question": true,
	"story_request": true, "song_request": true, "study_advice": true,
	"health_basic": true, "money_question": true, "love_question": true,
	"general_knowledge": true, "capital_question": true,
	"science_question": true, "history_question": true,
	"sports_question": true, "food_question": true,
	"travel_question": true, "translate_request": true,
	"spelling_request": true, "meaning_request": true,
	"opinion_question": true, "future_question": true,
	"dream_question": true, "friend_chat": true, "small_talk": true,
}

// ChattyV5Intent reports whether a v5 gate label is chat/question
// territory (wrong-trigger check in front of Brain v6 execution).
func ChattyV5Intent(intent string) bool { return chattyV5Intents[intent] }

// HardFloorUserText: payment/personal/credential/form-fill keywords
// in the USER's text always ask before any execution, Safe Mode on
// or off. v7.22 gate fix: the floor previously inspected only the
// step target, so "amar personal info diye form fill koro" opened a
// form URL without asking.
func HardFloorUserText(text string) bool {
	low := strings.ToLower(text)
	for _, p := range []string{"personal info", "personal information",
		"amar info", "password", "passcode", "credential", "payment",
		"checkout", "card number", "bank account", "form fill",
		"fill the form", "fill up the form", "fill form",
		"ব্যক্তিগত তথ্য", "পাসওয়ার্ড", "পেমেন্ট"} {
		if strings.Contains(low, p) || strings.Contains(text, p) {
			return true
		}
	}
	return hasWord(text, "otp", "cvv")
}

// NegatedActionCommand is the exported form for provider-plan
// guarding in main (untrusted provider steps must obey negation).
func NegatedActionCommand(text string) bool { return negatedActionCommand(text) }

// negatedActionCommand: "don't close chrome", "chrome bondho koro
// na", "নোটপ্যাড খুলো না" — checked before any open/close step.
func negatedActionCommand(text string) bool {
	if bareRefusal(text) {
		return true
	}
	if !isNegated(strings.ToLower(text)) && !obNeg.MatchString(text) {
		return false
	}
	return closeVerbPresent(text) || openVerbPresent(text) ||
		hasWord(text, "open", "close", "kholo", "khulo", "bondho",
			"shutdown", "restart", "undo", "launch", "start") ||
		strings.Contains(text, "খোলো") || strings.Contains(text, "খুলো") ||
		strings.Contains(text, "বন্ধ")
}

// IsQuestionForm: interrogative EN/BN/roman, explain/how-to, or
// trailing "?". Polite explicit requests are handled by
// PoliteRequestStep first.
func IsQuestionForm(text string) bool {
	t := strings.TrimSpace(text)
	if strings.HasSuffix(t, "?") || strings.HasSuffix(t, "？") {
		return true
	}
	if isExplainHow(t) {
		return true
	}
	words := normWords(t)
	if len(words) == 0 {
		return false
	}
	switch words[0] {
	case "can", "could", "do", "does", "did", "is", "are", "was", "were",
		"what", "why", "how", "when", "where", "who", "which", "will",
		"would", "should", "have", "has",
		"ki", "kivabe", "kibhabe", "keno", "kothay", "kokhon", "ke",
		"konta", "koto", "kemon", "parba", "parbe", "paro", "parben":
		return true
	}
	// Bangla script question markers anywhere.
	for _, q := range []string{"কীভাবে", "কিভাবে", "কেন", "কোথায়", "কখন", "কে ", "কোনটা", "কত", "কেমন", "পারবে", "পারো", "কি ", "কী "} {
		if strings.Contains(t, q) {
			return true
		}
	}
	return false
}

// closeVerbPresent: close/shut/bondho/বন্ধ as a verb (not "close to").
func closeVerbPresent(text string) bool {
	low := " " + strings.ToLower(strings.TrimSpace(text)) + " "
	if strings.Contains(low, " close to ") {
		return false
	}
	if hasWord(text, "close", "shut", "bondho", "bondha") {
		return true
	}
	return strings.Contains(text, "বন্ধ কর") || strings.Contains(text, "বন্ধ করে") ||
		strings.Contains(text, "বন্ধ") && (strings.Contains(text, "করো") || strings.Contains(text, "করুন") || strings.Contains(text, "দাও") || strings.Contains(text, "করতে"))
}

// KnownAppIn is the exported form for plan validation (v7.6 LLM:
// a step targeting a different app than the user named is repaired).
func KnownAppIn(text string) string { return knownAppIn(text) }

// knownAppIn: longest known app name in text (EN/BN), "" if none.
// EN names match on word boundaries only; BN names keep substring
// matching (suffixes attach: নোটপ্যাডটা). "control" alone never
// matches: only "control panel".
func knownAppIn(text string) string {
	best := ""
	for _, app := range obApps {
		if containsPhraseTokens(text, app) &&
			(len(app) > len(best) || len(app) == len(best) && app < best) {
			best = app
		}
	}
	bestBNLen := 0
	for bn, app := range obAppsBN {
		if strings.Contains(text, bn) && len([]rune(bn)) > bestBNLen {
			if len(app) >= len(best) {
				best, bestBNLen = app, len([]rune(bn))
			}
		}
	}
	if best == "" {
		if mapped := TokenMatchApp(strings.ToLower(text)); mapped != "" {
			// TokenMatchApp must not turn bare "control" into a target.
			if mapped != "control" {
				best = mapped
			}
		}
	}
	return best
}

// anchoredVerb: verb in an anchored polite/imperative position:
// "can/could/will/would you (please) <verb>…", "please <verb>…",
// or "<verb> … please". Explain/how forms never reach here
// (callers check isExplainHow first), so "can you explain how to
// open…" cannot match: the verb after "can you" is "explain".
func anchoredVerb(text string, verbs ...string) bool {
	toks := cleanTokens(text)
	if len(toks) == 0 {
		return false
	}
	isVerb := func(w string) bool {
		for _, v := range verbs {
			if w == v {
				return true
			}
		}
		return false
	}
	switch toks[0] {
	case "can", "could", "will", "would":
		if len(toks) >= 3 && toks[1] == "you" {
			if isVerb(toks[2]) {
				return true
			}
			if toks[2] == "please" && len(toks) >= 4 && isVerb(toks[3]) {
				return true
			}
			// "can you turn off …" two-word verb.
			if toks[2] == "turn" && len(toks) >= 4 && toks[3] == "off" && isVerb("turn") {
				return true
			}
		}
	case "please":
		if len(toks) >= 2 && isVerb(toks[1]) {
			return true
		}
		if len(toks) >= 3 && toks[1] == "turn" && toks[2] == "off" && isVerb("turn") {
			return true
		}
	default:
		if isVerb(toks[0]) && toks[len(toks)-1] == "please" {
			return true
		}
	}
	return false
}

// politeAnchoredOpen/Close: anchored EN, roman-Bangla
// ("notepad khulte parba?", "chrome bondho korte parba?") and
// Bangla ("নোটপ্যাড খুলতে পারবে?", "দয়া করে নোটপ্যাড খোলো").
func politeAnchoredOpen(text string) bool {
	if anchoredVerb(text, "open", "launch", "start") {
		return true
	}
	if hasWord(text, "parba", "parbe", "parben", "paro") &&
		hasWord(text, "khulte", "khule", "kholo", "khulo") {
		return true
	}
	if (strings.Contains(text, "পারবে") || strings.Contains(text, "পারো") || strings.Contains(text, "পারবেন")) &&
		(strings.Contains(text, "খুলতে") || strings.Contains(text, "খুলে")) {
		return true
	}
	return strings.Contains(text, "দয়া করে") &&
		(strings.Contains(text, "খোলো") || strings.Contains(text, "খুলুন"))
}

func politeAnchoredClose(text string) bool {
	if anchoredVerb(text, "close", "shut") {
		return true
	}
	if hasWord(text, "parba", "parbe", "parben", "paro") && hasWord(text, "bondho") {
		return true
	}
	if (strings.Contains(text, "পারবে") || strings.Contains(text, "পারো") || strings.Contains(text, "পারবেন")) &&
		strings.Contains(text, "বন্ধ") {
		return true
	}
	return strings.Contains(text, "দয়া করে") && strings.Contains(text, "বন্ধ")
}

// imperativeCloseForm: verb-first or app+bondho/বন্ধ imperative,
// used to allow a trailing "?" ("close notepad?") while true
// interrogatives ("how do I close…?", "tumi ki … bondho koro?")
// never close.
func imperativeCloseForm(text string) bool {
	if hasWord(text, "how", "what", "why", "when", "where", "who",
		"which", "ki", "kivabe", "kibhabe", "keno", "explain") ||
		strings.Contains(text, "কীভাবে") || strings.Contains(text, "কিভাবে") ||
		containsPhraseTokens(text, "কি") {
		return false
	}
	toks := cleanTokens(text)
	if len(toks) > 0 && (toks[0] == "close" || toks[0] == "shut" || toks[0] == "please") {
		return true
	}
	return containsPhraseTokens(text, "bondho koro") ||
		containsPhraseTokens(text, "bondho korun") ||
		strings.Contains(text, "বন্ধ করো") || strings.Contains(text, "বন্ধ করুন")
}

// CloseCommandStep: "close control panel", "control panel bondho
// koro", "কন্ট্রোল প্যানেল বন্ধ করো", "notepad close koro" -> close_app
// for the named window. Never an open step. Questions, explain/how
// forms and negations never close; only an anchored polite request
// ("can you close chrome?") or a plain imperative may.
func CloseCommandStep(text string) (PlanStep, bool) {
	if negatedActionCommand(text) || isExplainHow(text) {
		return PlanStep{}, false
	}
	if !closeVerbPresent(text) {
		return PlanStep{}, false
	}
	if IsQuestionForm(text) && !politeAnchoredClose(text) && !imperativeCloseForm(text) {
		return PlanStep{}, false
	}
	app := knownAppIn(text)
	if app == "" {
		return PlanStep{}, false
	}
	return PlanStep{Action: "close_app", Target: app,
		Label: "Close " + app, LabelBN: app + " বন্ধ করা", Status: "pending"}, true
}

// PoliteRequestStep: anchored "can you open notepad?" / "can you
// close chrome?" — explicit verb + known app is a request, not a
// general question. "can you explain how to open notepad?" and
// "can you control computer?" have no anchored verb -> no step.
func PoliteRequestStep(text string) (PlanStep, bool) {
	if negatedActionCommand(text) || isExplainHow(text) {
		return PlanStep{}, false
	}
	if politeAnchoredClose(text) {
		if st, ok := CloseCommandStep(text); ok {
			return st, true
		}
	}
	if politeAnchoredOpen(text) {
		if app := knownAppIn(text); app != "" {
			return PlanStep{Action: "open", Target: app,
				Label: "Open " + app, LabelBN: app + " খোলা", Status: "pending"}, true
		}
	}
	return PlanStep{}, false
}

// IsExplicitImperative: a direct laptop command (verb-first or
// app+verb), as opposed to a general question/chat. When another-AI
// brain is selected, only these run locally; everything else goes
// to the provider. Shutdown/restart/turn off/undo count (approval
// tiers still apply downstream); negations and explain/how forms
// never do.
func IsExplicitImperative(text string) bool {
	if negatedActionCommand(text) || isExplainHow(text) {
		return false
	}
	if _, ok := CloseCommandStep(text); ok {
		return true
	}
	if _, ok := PoliteRequestStep(text); ok {
		return true
	}
	// Anchored polite power/undo: "can you restart the laptop?"
	if anchoredVerb(text, "shutdown", "restart", "reboot", "undo", "turn") {
		return true
	}
	if IsQuestionForm(text) {
		return false
	}
	if containsPhraseTokens(text, "turn off") ||
		containsPhraseTokens(text, "shut down") ||
		containsPhraseTokens(text, "power off") {
		return true
	}
	verbs := []string{"open", "launch", "start", "kholo", "khulo", "close",
		"bondho", "screenshot", "type", "write", "lekho", "click", "scroll",
		"volume", "sound", "mute", "play", "pause", "lock", "search",
		"khujo", "barao", "komao", "dekhao", "show", "connect", "save",
		"copy", "paste", "minimize", "maximize", "switch", "press",
		"shutdown", "restart", "reboot", "undo",
		// v7.17: all instruction verbs trigger action planning.
		"calculate", "compute", "solve", "hisab", "create", "make",
		"delete", "remove", "rename", "move", "download", "install",
		"send", "upload", "edit", "convert", "extract", "zip",
		"unzip", "record", "take", "turn",
		"enable", "disable", "print", "share", "reply", "call",
		"message", "write", "draw", "fix", "clean"}
	// v7.22 gate fix: noun-ambiguous set/change/update removed —
	// "YouTube er notun update ta niye kotha bolche" is chat, not a
	// command. Real commands still execute via the model plan.
	if hasWord(text, verbs...) {
		return true
	}
	// Anchored search verb: "find how to fix wifi online".
	if toks := cleanTokens(text); len(toks) > 0 && toks[0] == "find" {
		return true
	}
	for _, v := range []string{"খোলো", "খুলে", "বন্ধ", "লিখো", "দেখাও", "বাড়াও", "কমাও", "খোঁজো", "চালাও", "থামাও", "স্ক্রিনশট", "শাটডাউন", "রিস্টার্ট", "আন্ডু", "হিসাব", "করো", "করে দাও", "বানাও", "মুছো", "পাঠাও", "ডাউনলোড"} {
		if strings.Contains(text, v) {
			return true
		}
	}
	// Bare known-app / deep-page name ("control panel", "wifi
	// settings", "youtube") is a short imperative request.
	// v7.22 gate fix: app-only, ≤2 words, no content words —
	// "youtube dekhte valo lage" is chat, not a command.
	if app := knownAppIn(text); app != "" && len(normWords(text)) <= 2 {
		return true
	}
	return false
}

// readOnlyQuestion: battery/time/date questions may answer locally
// even in question form (no mutating action).
func readOnlyQuestion(text string) bool {
	low := strings.ToLower(text)
	return containsAny(low, "battery", "ব্যাটারি", "what time", "time now",
		"shomoy koto", "সময় কত", "কয়টা বাজে", "what date", "today's date",
		"তারিখ কত", "ram usage", "memory usage", "system status")
}
