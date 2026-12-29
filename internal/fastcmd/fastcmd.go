// Package fastcmd is Orbital's exact local fast-command layer.
//
// Design adapted from Opensky (MIT, see NOTICE-opensky.txt and
// docs/OPENSKY-ADOPTION.md): a whole-phrase, anchored match runs locally
// with no model call and no screenshot; anything that does not match
// exactly falls through to the Brain / selected AI. This is an original
// Go implementation; no Opensky code is copied.
//
// Gate safety is the point of the package. Parse never fuzzy-matches a
// fragment of a longer request, and it rejects questions, negations and
// chat, so "don't scroll" and "how to scroll?" can never become actions.
// The only exceptions are literal payloads: the text after type/label/
// expect is data, not syntax, so `type do not scroll` types that text.
//
// Parse is pure: no I/O, no state. Two commands need caller state and
// say so in their Kind:
//   - KindScrollMore ("a little more"): Amount is the step size; the
//     caller applies the direction of the last successful scroll, and
//     only within a short window (Opensky uses 15s, single use, cleared
//     by any intervening command or Stop). With no live direction the
//     caller must drop it, never guess.
//   - KindClickNumber: Amount is the overlay number; the caller must
//     have a live numbers overlay (see docs/OPENSKY-ADOPTION.md) and
//     must re-verify the control before clicking.
package fastcmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Kind identifies a fast command. Values are stable strings so they can
// be logged and shown in diagnostics.
type Kind string

const (
	KindScroll         Kind = "scroll"           // Arg: "up"|"down", Amount: signed dy (down > 0)
	KindScrollMore     Kind = "scroll_more"      // Amount: unsigned step; caller supplies last direction
	KindOpenFolder     Kind = "open_folder"      // Arg: downloads|documents|desktop|home
	KindNextTab        Kind = "next_tab"         //
	KindPreviousTab    Kind = "previous_tab"     //
	KindZoomIn         Kind = "zoom_in"          //
	KindZoomOut        Kind = "zoom_out"         //
	KindDoubleClick    Kind = "double_click"     // at the current pointer
	KindRightClick     Kind = "right_click"      // at the current pointer
	KindBold           Kind = "bold_selection"   //
	KindItalic         Kind = "italic_selection" //
	KindUnderline      Kind = "underline_selection"
	KindLabel          Kind = "label"           // Arg: literal label text (case preserved)
	KindScreenshot     Kind = "screenshot"      //
	KindShowNumbers    Kind = "show_numbers"    //
	KindHideNumbers    Kind = "hide_numbers"    //
	KindClickNumber    Kind = "click_number"    // Amount: 1..MaxNumber, Arg: same as decimal
	KindPress          Kind = "press"           // Arg: canonical chord, e.g. "ctrl+shift+t", "primary+l"
	KindType           Kind = "type"            // Arg: literal text (case preserved)
	KindSaveWorkflow   Kind = "save_workflow"   // Arg: normalized name, Steps: validated steps
	KindRunWorkflow    Kind = "run_workflow"    // Arg: normalized name
	KindListWorkflows  Kind = "list_workflows"  //
	KindDeleteWorkflow Kind = "delete_workflow" // Arg: normalized name
	KindExpect         Kind = "expect"          // Arg: control name, optional condition prefix kept
)

// Cmd is one parsed fast command. Only the fields named for its Kind
// (above) are set.
type Cmd struct {
	Kind   Kind
	Arg    string
	Amount int
	Steps  []string
}

const (
	// Scroll amounts follow Opensky's proven defaults (app/shortcuts.js):
	// a plain scroll is 600, "a bit" is 200. Orbital's executor owns the
	// mapping from these units to wheel notches / pixels per platform.
	ScrollDefault = 600
	ScrollSmall   = 200
	ScrollLarge   = 1200
	// ScrollMax caps an explicit numeric amount ("scroll down 400").
	ScrollMax = 3000
	// MaxNumber caps the numbers overlay at 20 (Arena audit; Opensky
	// allows 48, but more than 20 badges are unreadable and crowd
	// each other out). Matches system.MaxNumberedElements and
	// ui.MaxOverlayItems.
	MaxNumber = 20
	// MaxWorkflowSteps bounds a saved workflow. Opensky caps a model
	// batch and a workflow at 8; Orbital allows 16 saved steps and the
	// executor must still look again between mutating steps.
	MaxWorkflowSteps = 16
	// MaxLiteralRunes caps type/label payloads (Opensky: 5000 chars).
	MaxLiteralRunes = 5000
	// MaxExpectRunes caps an expect control name (Opensky: 96).
	MaxExpectRunes = 96
	// MaxPlainStepRunes caps a plain-instruction workflow step.
	MaxPlainStepRunes = 500
)

// ---------------------------------------------------------------------------
// Normalization and gates
// ---------------------------------------------------------------------------

var (
	spaceRe = regexp.MustCompile(`\s+`)
	// Wake / politeness prefixes. "orbital" is Orbital's wake word; the
	// can/could-you form is a polite imperative, not a question, but
	// only when the remainder is an exact command (see Parse).
	prefixRe = regexp.MustCompile(`(?i)^(?:(?:hey|hi)[, ]+)?orbital[,!. ]+|^(?:please[, ]+)?(?:can|could)\s+you\s+(?:please\s+)?|^please[, ]+`)
)

// normalize lowercases, collapses whitespace and strips one trailing
// sentence punctuation run (. or !). A trailing "?" is NOT stripped
// here: question handling is explicit in Parse.
func normalize(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "’", "'")
	s = spaceRe.ReplaceAllString(s, " ")
	s = strings.TrimRight(s, ".!")
	return strings.TrimSpace(s)
}

func tokens(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Fields(s)
}

func hasToken(s string, words ...string) bool {
	for _, t := range tokens(s) {
		for _, w := range words {
			if t == w {
				return true
			}
		}
	}
	return false
}

// questionStarters: interrogative first words (EN + roman Bangla).
// can/could are absent: "can you <exact command>" is handled as a
// polite imperative prefix, and any other can/could form simply fails
// to match an anchored pattern.
var questionStarters = map[string]bool{
	"how": true, "what": true, "why": true, "when": true, "where": true,
	"who": true, "whom": true, "which": true, "whose": true,
	"do": true, "does": true, "did": true, "is": true, "are": true,
	"was": true, "were": true, "will": true, "would": true,
	"should": true, "have": true, "has": true, "may": true,
	"kivabe": true, "kibhabe": true, "ki": true, "keno": true,
	"kothay": true, "kokhon": true, "konta": true, "kemon": true,
	"koto": true, "parba": true, "parbe": true, "paro": true,
	"parben": true, "ke": true,
	// Bangla script interrogatives.
	"কিভাবে": true, "কীভাবে": true, "কি": true, "কী": true,
	"কেন": true, "কোথায়": true, "কখন": true, "কোনটা": true,
	"কেমন": true, "কত": true, "কে": true,
}

// negationTokens anywhere in a non-literal command reject it. Roman
// Bangla negation is post-verbal ("scroll koro na"), so "na" and the
// fused "korona"/"korbe na" forms are covered. "no"/"not" are safe to
// reject outright: no valid non-literal command contains them.
var negationTokens = []string{
	"don't", "dont", "never", "not", "no", "na", "korona", "korbena",
	"korbe", "bondho", "stop", "tham", "thamo",
	// Bangla script negation (post-verbal "করো না", "করবে না").
	"না", "করো না", "করবে না", "করবেন না", "বন্ধ", "থামো", "থাম",
}

// gated reports whether normalized non-literal text is a question,
// negation or explain/how-to request and must not become an action.
func gated(norm string) bool {
	toks := tokens(norm)
	if len(toks) == 0 {
		return true
	}
	if questionStarters[toks[0]] {
		return true
	}
	// Explain/how-to anywhere: "scroll down kivabe", "explain scroll".
	if hasToken(norm, "kivabe", "kibhabe", "keno", "explain", "bujhiye",
		"কিভাবে", "কীভাবে", "কেন", "বুঝিয়ে") {
		return true
	}
	if strings.Contains(norm, "do not") || strings.Contains(norm, "no need") ||
		strings.Contains(norm, "করো না") || strings.Contains(norm, "করবে না") ||
		strings.Contains(norm, "করবেন না") {
		return true
	}
	return hasToken(norm, negationTokens...)
}

// ---------------------------------------------------------------------------
// Parse
// ---------------------------------------------------------------------------

var (
	// Literal-payload commands are matched on the original text so the
	// payload keeps its case and punctuation.
	typeRe   = regexp.MustCompile(`(?is)^type\s*:\s*(.+)$|^type\s+(.+)$|^lekho\s*:\s*(.+)$|^lekho\s+(.+)$|^লেখো\s*:\s*(.+)$|^লেখো\s+(.+)$|^লিখো\s+(.+)$`)
	labelRe  = regexp.MustCompile(`(?is)^label\s+(.+)$`)
	expectRe = regexp.MustCompile(`(?is)^expect\s+(.+)$`)
	saveRe   = regexp.MustCompile(`(?is)^save\s+workflow\s+(.+?)\s*:\s*(.+)$`)
)

// stripPrefix removes one wake/politeness prefix from original-case
// text, reporting whether a can/could-you polite form was used (that
// form may carry a trailing "?" and still be a command).
func stripPrefix(s string) (rest string, politeQuestion bool) {
	loc := prefixRe.FindStringIndex(s)
	if loc == nil || loc[0] != 0 {
		return s, false
	}
	matched := strings.ToLower(s[:loc[1]])
	return strings.TrimSpace(s[loc[1]:]), strings.Contains(matched, "you")
}

// Parse matches text against the exact fast-command set (English +
// roman Bangla variants). ok=false means "not a fast command": the
// caller routes the text to the Brain / selected AI exactly as before.
// Parse never returns a partial or guessed command.
func Parse(text string) (Cmd, bool) {
	orig := strings.TrimSpace(text)
	if orig == "" {
		return Cmd{}, false
	}
	rest, polite := stripPrefix(orig)
	if rest == "" {
		return Cmd{}, false
	}

	// Literal-payload commands first: their payload is data, so a "?"
	// or a negation inside it is content, not a gate trigger. The
	// command word itself is still gated below because the anchored
	// patterns require it at the very start ("don't type x" and
	// "how to type x" cannot match).
	if cmd, ok, handled := parseLiteral(rest); handled {
		return cmd, ok
	}

	// Everything else: a trailing "?" makes it a question, except the
	// polite imperative "can you scroll down?".
	norm := normalize(rest)
	question := strings.HasSuffix(norm, "?")
	if question {
		if !polite {
			return Cmd{}, false
		}
		norm = strings.TrimSpace(strings.TrimSuffix(norm, "?"))
	}
	// Trailing "please" is politeness, not syntax.
	norm = strings.TrimSpace(strings.TrimSuffix(norm, " please"))
	norm = strings.TrimSpace(strings.TrimSuffix(norm, ", please"))
	if gated(norm) {
		return Cmd{}, false
	}
	return parseNormalized(norm)
}

// parseLiteral handles type/label/expect/save-workflow. handled=false
// means the text does not start with one of those command words.
func parseLiteral(rest string) (cmd Cmd, ok bool, handled bool) {
	lower := strings.ToLower(rest)
	switch {
	case hasWordPrefix(lower, "type") || hasWordPrefix(lower, "lekho") ||
		hasWordPrefix(lower, "লেখো") || hasWordPrefix(lower, "লিখো"):
		m := typeRe.FindStringSubmatch(rest)
		if m == nil {
			return Cmd{}, false, true
		}
		arg := firstGroup(m[1:])
		if !validLiteral(arg) {
			return Cmd{}, false, true
		}
		return Cmd{Kind: KindType, Arg: arg}, true, true
	case hasWordPrefix(lower, "label"):
		m := labelRe.FindStringSubmatch(rest)
		if m == nil || !validLiteral(strings.TrimSpace(m[1])) {
			return Cmd{}, false, true
		}
		return Cmd{Kind: KindLabel, Arg: strings.TrimSpace(m[1])}, true, true
	case hasWordPrefix(lower, "expect"):
		m := expectRe.FindStringSubmatch(rest)
		if m == nil {
			return Cmd{}, false, true
		}
		arg := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(m[1]), ".!"))
		if arg == "" || utf8.RuneCountInString(arg) > MaxExpectRunes {
			return Cmd{}, false, true
		}
		return Cmd{Kind: KindExpect, Arg: arg}, true, true
	case strings.HasPrefix(lower, "save workflow"):
		m := saveRe.FindStringSubmatch(rest)
		if m == nil {
			return Cmd{}, false, true
		}
		name, valid := NormalizeWorkflowName(m[1])
		if !valid {
			return Cmd{}, false, true
		}
		steps, valid := splitSteps(m[2])
		if !valid {
			return Cmd{}, false, true
		}
		return Cmd{Kind: KindSaveWorkflow, Arg: name, Steps: steps}, true, true
	}
	return Cmd{}, false, false
}

func hasWordPrefix(lower, word string) bool {
	if !strings.HasPrefix(lower, word) {
		return false
	}
	rest := lower[len(word):]
	return rest == "" || rest[0] == ' ' || rest[0] == ':' || rest[0] == '\t'
}

func firstGroup(groups []string) string {
	for _, g := range groups {
		if strings.TrimSpace(g) != "" {
			return strings.TrimSpace(g)
		}
	}
	return ""
}

func validLiteral(arg string) bool {
	return arg != "" && utf8.RuneCountInString(arg) <= MaxLiteralRunes
}

// splitSteps splits "step; step" and validates every step.
func splitSteps(s string) ([]string, bool) {
	parts := strings.Split(s, ";")
	if len(parts) == 0 || len(parts) > MaxWorkflowSteps {
		return nil, false
	}
	steps := make([]string, 0, len(parts))
	for _, p := range parts {
		step := strings.TrimSpace(p)
		if step == "" || !ValidateStep(step) {
			return nil, false
		}
		steps = append(steps, step)
	}
	return steps, true
}

// ---------------------------------------------------------------------------
// Normalized (non-literal) commands
// ---------------------------------------------------------------------------

var (
	// scroll down | scroll up 400 | scroll down a bit | scroll down a
	// little more | ektu niche scroll koro | niche scroll koro |
	// scroll down koro | aro ektu niche scroll koro
	scrollENRe  = regexp.MustCompile(`^scroll (up|down)(?: (a (?:little(?: bit)?|bit)(?: more)?|more|again|onek|beshi|ektu|olpo|samanno|\d{1,4}))?(?: koro| korun)?$`)
	scrollBNRe  = regexp.MustCompile(`^(?:(ektu|olpo|samanno|onek|beshi) )?(niche|upore|upor|nich) scroll(?: koro| korun| dao)?$`)
	scrollBN2Re = regexp.MustCompile(`^scroll (niche|upore)(?: koro| korun)?$`)
	// Follow-up with no direction: caller applies the last direction.
	scrollMoreRe = regexp.MustCompile(`^(?:a (?:little(?: bit)?|bit) more|scroll a (?:little(?: bit)?|bit) more|aro ektu(?: scroll)?(?: koro)?|aro (?:ektu )?scroll koro)$`)

	openFolderRe   = regexp.MustCompile(`^open (?:up )?(?:(?:my|the|amar) )?([a-z]+)(?: folder)?$`)
	openFolderBNRe = regexp.MustCompile(`^(?:amar )?(downloads|download|documents|document|desktop|home)(?: folder)?(?: ta)? (?:kholo|khulo|open koro|khule dao)$`)

	nextTabRe        = regexp.MustCompile(`^(?:(?:go|switch) to (?:the )?)?next tab(?: e jao| e jao to)?$|^porer tab(?: e jao)?$|^next tab e jao$`)
	prevTabRe        = regexp.MustCompile(`^(?:(?:go|switch) to (?:the )?)?(?:previous|prev|ager) tab(?: e jao)?$|^ager tab(?: e jao)?$|^previous tab e jao$`)
	zoomInRe         = regexp.MustCompile(`^zoom in(?: koro)?$|^zoom boro koro$`)
	zoomOutRe        = regexp.MustCompile(`^zoom out(?: koro)?$|^zoom choto koro$|^zoom chhoto koro$`)
	doubleClickRe    = regexp.MustCompile(`^double[ -]?click(?: koro)?$|^dui bar click koro$`)
	rightClickRe     = regexp.MustCompile(`^right[ -]?click(?: koro)?$|^dan dike click koro$`)
	screenshotRe     = regexp.MustCompile(`^(?:take a |copy a )?screenshot(?: nao| tolo| koro)?$`)
	showNumbersRe    = regexp.MustCompile(`^show (?:the )?numbers$|^numbers? (?:gulo )?dekhao$|^show numbers koro$`)
	hideNumbersRe    = regexp.MustCompile(`^hide (?:the )?numbers$|^numbers? (?:gulo )?lukao$`)
	listWorkflowsRe  = regexp.MustCompile(`^list workflows$|^workflows? list dekhao$|^workflows dekhao$`)
	runWorkflowRe    = regexp.MustCompile(`^run workflow (.+)$|^workflow (.+?) chalao$|^(.+?) workflow chalao$`)
	deleteWorkflowRe = regexp.MustCompile(`^delete workflow (.+)$|^workflow (.+?) delete koro$`)
	clickNumberRe    = regexp.MustCompile(`^click (?:number )?(.+)$|^(.+?) number e click koro$|^number (.+?) (?:e )?click koro$|^(.+?) নম্বরে ক্লিক করো$|^নম্বর (.+?) ক্লিক করো$|^(.+?) নম্বর ক্লিক করো$`)
	pressRe          = regexp.MustCompile(`^press (.+)$|^(.+?) (?:chap dao|press koro)$`)
)

var folders = map[string]string{
	"downloads": "downloads", "download": "downloads",
	"documents": "documents", "document": "documents",
	"desktop": "desktop",
	"home":    "home",
}

// formatKinds maps the selection-formatting phrases (EN + roman).
var formatKinds = map[string]Kind{
	"bold": KindBold, "bold selection": KindBold,
	"bold the selection": KindBold, "bold selected text": KindBold,
	"make it bold": KindBold, "make selection bold": KindBold,
	"bold koro": KindBold, "selection bold koro": KindBold,
	"selected text bold koro": KindBold,
	"italic":                  KindItalic, "italicize": KindItalic,
	"italic selection": KindItalic, "italicize the selection": KindItalic,
	"italicize selected text": KindItalic, "make it italic": KindItalic,
	"italic koro": KindItalic, "selection italic koro": KindItalic,
	"underline": KindUnderline, "underline selection": KindUnderline,
	"underline the selection": KindUnderline,
	"underline selected text": KindUnderline, "make it underline": KindUnderline,
	"underline koro": KindUnderline, "selection underline koro": KindUnderline,
	"underline dao": KindUnderline,
}

// exactPhrases: whole-phrase Bangla script + extra roman Bangla fast
// commands (v7.28.12, Opensky exact-phrase design). Anchored by map
// lookup on the fully normalized text — never a fragment match, and
// gated() has already rejected questions/negations before this runs.
var exactPhrases = map[string]Cmd{
	// Scroll — Bangla script.
	"নিচে স্ক্রল করো":      {Kind: KindScroll, Arg: "down", Amount: ScrollDefault},
	"নিচে স্ক্রল করুন":     {Kind: KindScroll, Arg: "down", Amount: ScrollDefault},
	"উপরে স্ক্রল করো":      {Kind: KindScroll, Arg: "up", Amount: -ScrollDefault},
	"উপরে স্ক্রল করুন":     {Kind: KindScroll, Arg: "up", Amount: -ScrollDefault},
	"একটু নিচে স্ক্রল করো": {Kind: KindScroll, Arg: "down", Amount: ScrollSmall},
	"একটু উপরে স্ক্রল করো": {Kind: KindScroll, Arg: "up", Amount: -ScrollSmall},
	"অনেক নিচে স্ক্রল করো": {Kind: KindScroll, Arg: "down", Amount: ScrollLarge},
	"অনেক উপরে স্ক্রল করো": {Kind: KindScroll, Arg: "up", Amount: -ScrollLarge},
	"নিচে নামো":            {Kind: KindScroll, Arg: "down", Amount: ScrollDefault},
	"উপরে ওঠো":             {Kind: KindScroll, Arg: "up", Amount: -ScrollDefault},
	"আরো একটু":             {Kind: KindScrollMore, Amount: ScrollSmall},
	"আরো একটু স্ক্রল করো":  {Kind: KindScrollMore, Amount: ScrollSmall},
	// Scroll — extra roman.
	"niche namo":            {Kind: KindScroll, Arg: "down", Amount: ScrollDefault},
	"upore utho":            {Kind: KindScroll, Arg: "up", Amount: -ScrollDefault},
	"aro niche scroll koro": {Kind: KindScroll, Arg: "down", Amount: ScrollDefault},
	"aro upore scroll koro": {Kind: KindScroll, Arg: "up", Amount: -ScrollDefault},
	// Folders — Bangla script.
	"ডাউনলোড খোলো":      {Kind: KindOpenFolder, Arg: "downloads"},
	"ডাউনলোডস খোলো":     {Kind: KindOpenFolder, Arg: "downloads"},
	"ডকুমেন্ট খোলো":     {Kind: KindOpenFolder, Arg: "documents"},
	"ডকুমেন্টস খোলো":    {Kind: KindOpenFolder, Arg: "documents"},
	"ডেস্কটপ খোলো":      {Kind: KindOpenFolder, Arg: "desktop"},
	"হোম খোলো":          {Kind: KindOpenFolder, Arg: "home"},
	"আমার ডাউনলোড খোলো": {Kind: KindOpenFolder, Arg: "downloads"},
	// Tabs / zoom / click — Bangla script.
	"পরের ট্যাব": {Kind: KindNextTab}, "পরের ট্যাবে যাও": {Kind: KindNextTab},
	"আগের ট্যাব": {Kind: KindPreviousTab}, "আগের ট্যাবে যাও": {Kind: KindPreviousTab},
	"জুম বড় করো": {Kind: KindZoomIn}, "জুম ছোট করো": {Kind: KindZoomOut},
	"ডাবল ক্লিক করো":   {Kind: KindDoubleClick},
	"রাইট ক্লিক করো":   {Kind: KindRightClick},
	"দুইবার ক্লিক করো": {Kind: KindDoubleClick},
	// Screenshot / numbers — Bangla script.
	"স্ক্রিনশট নাও": {Kind: KindScreenshot}, "স্ক্রিনশট তোলো": {Kind: KindScreenshot},
	"নম্বর দেখাও": {Kind: KindShowNumbers}, "নম্বরগুলো দেখাও": {Kind: KindShowNumbers},
	"নম্বর লুকাও": {Kind: KindHideNumbers}, "নম্বরগুলো লুকাও": {Kind: KindHideNumbers},
	// Formatting — Bangla script.
	"বোল্ড করো": {Kind: KindBold}, "ইটালিক করো": {Kind: KindItalic},
	"আন্ডারলাইন করো": {Kind: KindUnderline}, "আন্ডারলাইন দাও": {Kind: KindUnderline},
}

func parseNormalized(norm string) (Cmd, bool) {
	if cmd, ok := exactPhrases[norm]; ok {
		return cmd, true
	}
	if kind, ok := formatKinds[norm]; ok {
		return Cmd{Kind: kind}, true
	}
	switch {
	case nextTabRe.MatchString(norm):
		return Cmd{Kind: KindNextTab}, true
	case prevTabRe.MatchString(norm):
		return Cmd{Kind: KindPreviousTab}, true
	case zoomInRe.MatchString(norm):
		return Cmd{Kind: KindZoomIn}, true
	case zoomOutRe.MatchString(norm):
		return Cmd{Kind: KindZoomOut}, true
	case doubleClickRe.MatchString(norm):
		return Cmd{Kind: KindDoubleClick}, true
	case rightClickRe.MatchString(norm):
		return Cmd{Kind: KindRightClick}, true
	case screenshotRe.MatchString(norm):
		return Cmd{Kind: KindScreenshot}, true
	case showNumbersRe.MatchString(norm):
		return Cmd{Kind: KindShowNumbers}, true
	case hideNumbersRe.MatchString(norm):
		return Cmd{Kind: KindHideNumbers}, true
	case listWorkflowsRe.MatchString(norm):
		return Cmd{Kind: KindListWorkflows}, true
	case scrollMoreRe.MatchString(norm):
		return Cmd{Kind: KindScrollMore, Amount: ScrollSmall}, true
	}

	if m := scrollENRe.FindStringSubmatch(norm); m != nil {
		if n, err := strconv.Atoi(m[2]); err == nil && n == 0 {
			return Cmd{}, false // "scroll down 0" is not a command
		}
		return scrollCmd(m[1], m[2]), true
	}
	if m := scrollBNRe.FindStringSubmatch(norm); m != nil {
		dir := "down"
		if m[2] == "upore" || m[2] == "upor" {
			dir = "up"
		}
		return scrollCmd(dir, m[1]), true
	}
	if m := scrollBN2Re.FindStringSubmatch(norm); m != nil {
		dir := "down"
		if m[1] == "upore" {
			dir = "up"
		}
		return scrollCmd(dir, ""), true
	}
	if m := openFolderRe.FindStringSubmatch(norm); m != nil {
		if folder, ok := folders[m[1]]; ok {
			return Cmd{Kind: KindOpenFolder, Arg: folder}, true
		}
		return Cmd{}, false // open <app> is Brain work, not fastcmd
	}
	if m := openFolderBNRe.FindStringSubmatch(norm); m != nil {
		return Cmd{Kind: KindOpenFolder, Arg: folders[m[1]]}, true
	}
	if m := runWorkflowRe.FindStringSubmatch(norm); m != nil {
		raw := firstGroup(m[1:])
		// "run workflow x with y" is not silently folded into the
		// name; input binding is a later design (see adoption doc).
		if hasToken(raw, "with") {
			return Cmd{}, false
		}
		if name, ok := NormalizeWorkflowName(raw); ok {
			return Cmd{Kind: KindRunWorkflow, Arg: name}, true
		}
		return Cmd{}, false
	}
	if m := deleteWorkflowRe.FindStringSubmatch(norm); m != nil {
		if name, ok := NormalizeWorkflowName(firstGroup(m[1:])); ok {
			return Cmd{Kind: KindDeleteWorkflow, Arg: name}, true
		}
		return Cmd{}, false
	}
	if m := clickNumberRe.FindStringSubmatch(norm); m != nil {
		if n, ok := parseNumberChoice(firstGroup(m[1:])); ok {
			return Cmd{Kind: KindClickNumber, Arg: strconv.Itoa(n), Amount: n}, true
		}
		// "click the button" / "click three dots" name a target for
		// vision; they are never a number choice.
		return Cmd{}, false
	}
	if m := pressRe.FindStringSubmatch(norm); m != nil {
		if chord, ok := NormalizeChord(firstGroup(m[1:])); ok {
			return Cmd{Kind: KindPress, Arg: chord}, true
		}
		return Cmd{}, false
	}
	return Cmd{}, false
}

// scrollCmd builds a signed scroll. amountWord is "", a size word, or
// an explicit number (capped at ScrollMax; 0 is rejected by caller
// patterns only if numeric zero reaches here, so guard it).
func scrollCmd(dir, amountWord string) Cmd {
	amount := ScrollDefault
	switch {
	case amountWord == "":
	case strings.HasPrefix(amountWord, "a "),
		amountWord == "ektu", amountWord == "olpo", amountWord == "samanno":
		amount = ScrollSmall
	case amountWord == "onek", amountWord == "beshi":
		amount = ScrollLarge
	case amountWord == "more", amountWord == "again":
		amount = ScrollDefault
	default:
		if n, err := strconv.Atoi(amountWord); err == nil {
			amount = n
		}
	}
	if amount > ScrollMax {
		amount = ScrollMax
	}
	if dir == "up" {
		amount = -amount
	}
	return Cmd{Kind: KindScroll, Arg: dir, Amount: amount}
}

// ---------------------------------------------------------------------------
// Number choices ("click 2", "click two", "dui number e click koro")
// ---------------------------------------------------------------------------

var numberWords = func() map[string]int {
	words := []string{"zero", "one", "two", "three", "four", "five",
		"six", "seven", "eight", "nine", "ten", "eleven", "twelve",
		"thirteen", "fourteen", "fifteen", "sixteen", "seventeen",
		"eighteen", "nineteen"}
	m := map[string]int{}
	for i, w := range words {
		m[w] = i
	}
	for _, tens := range []struct {
		word string
		base int
	}{{"twenty", 20}, {"thirty", 30}, {"forty", 40}} {
		m[tens.word] = tens.base
		for i := 1; i <= 9; i++ {
			m[tens.word+" "+words[i]] = tens.base + i
			m[tens.word+"-"+words[i]] = tens.base + i
		}
	}
	// Roman Bangla numerals (common spellings).
	for word, n := range map[string]int{
		"ek": 1, "dui": 2, "tin": 3, "char": 4, "pach": 5, "panch": 5,
		"choy": 6, "shat": 7, "sat": 7, "at": 8, "noy": 9, "dosh": 10,
		"egaro": 11, "baro": 12, "tero": 13, "choddo": 14, "ponero": 15,
		"sholo": 16, "sotero": 17, "atharo": 18, "unish": 19, "bish": 20,
	} {
		m[word] = n
	}
	// Bangla script numerals.
	for word, n := range map[string]int{
		"এক": 1, "দুই": 2, "তিন": 3, "চার": 4, "পাঁচ": 5,
		"ছয়": 6, "সাত": 7, "আট": 8, "নয়": 9, "দশ": 10,
		"এগারো": 11, "বারো": 12, "তেরো": 13, "চৌদ্দ": 14, "পনেরো": 15,
		"ষোলো": 16, "সতেরো": 17, "আঠারো": 18, "উনিশ": 19, "বিশ": 20,
	} {
		m[word] = n
	}
	return m
}()

// parseNumberChoice accepts exactly one number in 1..MaxNumber, as
// digits or a number word. Anything else ("three dots", "10:30",
// "100%", "0", "49") is not a choice.
func parseNumberChoice(s string) (int, bool) {
	s = strings.TrimSpace(s)
	// Bangla digits ০-৯ fold to ASCII ("২" -> "2").
	s = strings.Map(func(r rune) rune {
		if r >= '০' && r <= '৯' {
			return '0' + (r - '০')
		}
		return r
	}, s)
	if n, err := strconv.Atoi(s); err == nil {
		if n >= 1 && n <= MaxNumber {
			return n, true
		}
		return 0, false
	}
	if n, ok := numberWords[s]; ok && n >= 1 && n <= MaxNumber {
		return n, true
	}
	return 0, false
}

// ---------------------------------------------------------------------------
// Key chords ("press ctrl+shift+t", "press control shift p")
// ---------------------------------------------------------------------------

var keyAliases = map[string]string{
	"control": "ctrl", "ctl": "ctrl",
	"cmd": "primary", "command": "primary",
	"win": "meta", "windows": "meta", "super": "meta", "os": "meta",
	"option": "alt", "opt": "alt",
	"return": "enter", "esc": "escape", "del": "delete",
	"spacebar": "space", "space bar": "space",
	"arrow up": "up", "arrow down": "down",
	"arrow left": "left", "arrow right": "right",
	"pgup": "pageup", "page up": "pageup",
	"pgdn": "pagedown", "page down": "pagedown",
	"equal": "=", "equals": "=", "minus": "-", "comma": ",",
	"period": ".", "dot": ".", "slash": "/",
}

var modifiers = map[string]bool{
	"primary": true, "ctrl": true, "alt": true, "shift": true, "meta": true,
}

var namedKeys = map[string]bool{
	"space": true, "enter": true, "tab": true, "escape": true,
	"backspace": true, "delete": true, "home": true, "end": true,
	"left": true, "right": true, "up": true, "down": true,
	"pageup": true, "pagedown": true,
}

// NormalizeChord canonicalizes a spoken/typed chord. "primary" is the
// platform command key (Ctrl on Windows, Cmd on macOS), following
// Opensky; the executor maps it. A modifier alone, an unknown key, a
// repeated modifier, or an empty component ("ctrl++c") is rejected.
// "press next"/"press prior" are rejected: those name buttons, not
// keys (Opensky reserves them the same way).
func NormalizeChord(s string) (string, bool) {
	s = normalize(s)
	if s == "" || s == "next" || s == "prior" {
		return "", false
	}
	// Hyphens join spoken keys ("ctrl-c", "page-down"); a trailing or
	// standalone "-" stays the minus key via the alias/char rules.
	hyphenRe := regexp.MustCompile(`([a-z])-([a-z0-9])`)
	for hyphenRe.MatchString(s) {
		s = hyphenRe.ReplaceAllString(s, "$1 $2")
	}
	var parts []string
	if strings.Contains(s, "+") {
		for _, p := range strings.Split(s, "+") {
			p = strings.TrimSpace(p)
			if p == "" {
				return "", false
			}
			// "command shift + p": split leading spoken modifiers.
			parts = append(parts, splitSpokenModifiers(p)...)
		}
	} else {
		parts = splitSpokenModifiers(s)
	}
	if len(parts) == 0 || len(parts) > 5 {
		return "", false
	}
	seen := map[string]bool{}
	for i, p := range parts {
		if alias, ok := keyAliases[p]; ok {
			p = alias
			parts[i] = p
		}
		last := i == len(parts)-1
		if !last {
			if !modifiers[p] || seen[p] {
				return "", false
			}
			seen[p] = true
			continue
		}
		if modifiers[p] {
			return "", false // a modifier cannot be pressed alone
		}
		if namedKeys[p] || isFunctionKey(p) {
			continue
		}
		if utf8.RuneCountInString(p) == 1 {
			r := []rune(p)[0]
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') ||
				strings.ContainsRune(",./=[]-\\;'", r) {
				continue
			}
		}
		return "", false
	}
	return strings.Join(parts, "+"), true
}

// splitSpokenModifiers splits "ctrl shift p" into modifiers + key,
// keeping multi-word key names ("page down") intact.
func splitSpokenModifiers(s string) []string {
	if alias, ok := keyAliases[s]; ok {
		return []string{alias}
	}
	words := strings.Fields(s)
	var out []string
	for len(words) > 1 && len(out) < 4 {
		w := words[0]
		if alias, ok := keyAliases[w]; ok {
			w = alias
		}
		if !modifiers[w] {
			break
		}
		out = append(out, w)
		words = words[1:]
	}
	return append(out, strings.Join(words, " "))
}

func isFunctionKey(s string) bool {
	if len(s) < 2 || s[0] != 'f' {
		return false
	}
	n, err := strconv.Atoi(s[1:])
	return err == nil && n >= 1 && n <= 12
}

// ---------------------------------------------------------------------------
// Workflow names and step validation
// ---------------------------------------------------------------------------

var workflowNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,47}$`)

// NormalizeWorkflowName lowercases a name and folds spaces/underscores
// to hyphens ("Find Text" -> "find-text"), as Opensky does. A valid
// name starts with a letter and is at most 48 chars of [a-z0-9-].
func NormalizeWorkflowName(s string) (string, bool) {
	name := strings.ToLower(strings.TrimSpace(s))
	name = strings.ReplaceAll(name, "_", "-")
	name = spaceRe.ReplaceAllString(name, "-")
	name = regexp.MustCompile(`-+`).ReplaceAllString(name, "-")
	if !workflowNameRe.MatchString(name) {
		return "", false
	}
	return name, true
}

// ValidateStep reports whether a workflow step may be saved: either an
// exact fast command (except workflow management and overlay-number
// commands, which cannot replay deterministically) or a plain
// instruction for the Brain. Questions and negations are never valid
// steps. A malformed fast-command attempt ("press banana",
// "click 99", "scroll sideways") is rejected rather than silently
// becoming a plain instruction.
func ValidateStep(step string) bool {
	step = strings.TrimSpace(step)
	if step == "" || utf8.RuneCountInString(step) > MaxLiteralRunes {
		return false
	}
	if cmd, ok := Parse(step); ok {
		switch cmd.Kind {
		case KindSaveWorkflow, KindRunWorkflow, KindListWorkflows,
			KindDeleteWorkflow, KindClickNumber, KindShowNumbers,
			KindHideNumbers, KindScrollMore:
			return false
		}
		return true
	}
	// Plain instruction: bounded, letter-bearing, not a question or
	// negation, and not a malformed reserved command.
	if utf8.RuneCountInString(step) > MaxPlainStepRunes {
		return false
	}
	norm := normalize(step)
	if strings.HasSuffix(norm, "?") || gated(norm) {
		return false
	}
	if !regexp.MustCompile(`[a-z]`).MatchString(norm) {
		return false
	}
	for _, prefix := range []string{
		"press ", "click ", "scroll ", "type", "label", "expect",
		"save workflow", "run workflow", "delete workflow",
		"list workflows", "show numbers", "hide numbers",
	} {
		if norm == strings.TrimSpace(prefix) || strings.HasPrefix(norm, prefix) {
			// "click the save button" is a plain target instruction,
			// not a malformed number choice; only a numeric-looking
			// click is reserved.
			if prefix == "click " && !regexp.MustCompile(`^click (?:number )?[+\-#]?\d`).MatchString(norm) &&
				!regexp.MustCompile(`^click (?:fifty|sixty|seventy|eighty|ninety)\b`).MatchString(norm) {
				continue
			}
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// Workflow store (JSON file persistence)
// ---------------------------------------------------------------------------

// Workflow is one saved workflow. Steps are stored exactly as typed
// (trimmed); runtime inputs are never stored.
type Workflow struct {
	Name      string    `json:"name"`
	Steps     []string  `json:"steps"`
	UpdatedAt time.Time `json:"updated_at"`
}

var (
	// ErrNotFound is returned by Load/Delete for a missing workflow.
	ErrNotFound = errors.New("fastcmd: workflow not found")
	// ErrExists is returned by Save when the name is taken. Following
	// Opensky, a name must be deleted before it is reused, so a save
	// can never silently clobber a working workflow.
	ErrExists = errors.New("fastcmd: workflow already exists (delete it first)")
	// ErrInvalid is returned for an invalid name or step.
	ErrInvalid = errors.New("fastcmd: invalid workflow")
)

// Store persists workflows as one JSON file (workflows.json) in a
// directory. Writes are atomic (temp file + rename) with 0600
// permissions; the directory is created 0700. A corrupt file is an
// error, never silently overwritten. Safe for concurrent use.
type Store struct {
	dir string
	mu  sync.Mutex
}

// NewStore returns a store rooted at dir (created on first Save).
func NewStore(dir string) *Store { return &Store{dir: dir} }

func (s *Store) path() string { return filepath.Join(s.dir, "workflows.json") }

type storeFile struct {
	Workflows []Workflow `json:"workflows"`
}

func (s *Store) loadAll() ([]Workflow, error) {
	data, err := os.ReadFile(s.path())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f storeFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("fastcmd: corrupt workflows file: %w", err)
	}
	// Re-validate on load: a hand-edited file must not smuggle in a
	// step that Save would have rejected.
	for _, wf := range f.Workflows {
		if _, ok := NormalizeWorkflowName(wf.Name); !ok ||
			len(wf.Steps) == 0 || len(wf.Steps) > MaxWorkflowSteps {
			return nil, fmt.Errorf("%w: %q", ErrInvalid, wf.Name)
		}
		for _, step := range wf.Steps {
			if !ValidateStep(step) {
				return nil, fmt.Errorf("%w: %q step %q", ErrInvalid, wf.Name, step)
			}
		}
	}
	return f.Workflows, nil
}

func (s *Store) saveAll(workflows []Workflow) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	sort.Slice(workflows, func(i, j int) bool {
		return workflows[i].Name < workflows[j].Name
	})
	data, err := json.MarshalIndent(storeFile{Workflows: workflows}, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, "workflows-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, s.path())
}

// Save validates and stores a new workflow. The name is normalized.
// It returns ErrExists if the name is taken (delete first to reuse).
func (s *Store) Save(name string, steps []string) error {
	normalized, ok := NormalizeWorkflowName(name)
	if !ok || len(steps) == 0 || len(steps) > MaxWorkflowSteps {
		return fmt.Errorf("%w: name or step count", ErrInvalid)
	}
	clean := make([]string, 0, len(steps))
	for _, step := range steps {
		step = strings.TrimSpace(step)
		if !ValidateStep(step) {
			return fmt.Errorf("%w: step %q", ErrInvalid, step)
		}
		clean = append(clean, step)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.loadAll()
	if err != nil {
		return err
	}
	for _, wf := range all {
		if wf.Name == normalized {
			return ErrExists
		}
	}
	all = append(all, Workflow{
		Name: normalized, Steps: clean, UpdatedAt: time.Now().UTC(),
	})
	return s.saveAll(all)
}

// SaveCmd saves a parsed KindSaveWorkflow command.
func (s *Store) SaveCmd(cmd Cmd) error {
	if cmd.Kind != KindSaveWorkflow {
		return fmt.Errorf("%w: not a save-workflow command", ErrInvalid)
	}
	return s.Save(cmd.Arg, cmd.Steps)
}

// Load returns one workflow by name (normalized before lookup).
func (s *Store) Load(name string) (Workflow, error) {
	normalized, ok := NormalizeWorkflowName(name)
	if !ok {
		return Workflow{}, fmt.Errorf("%w: name", ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.loadAll()
	if err != nil {
		return Workflow{}, err
	}
	for _, wf := range all {
		if wf.Name == normalized {
			return wf, nil
		}
	}
	return Workflow{}, ErrNotFound
}

// List returns all workflows sorted by name (empty if none saved).
func (s *Store) List() ([]Workflow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.loadAll()
	if err != nil {
		return nil, err
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Name < all[j].Name })
	if all == nil {
		all = []Workflow{}
	}
	return all, nil
}

// Names returns just the workflow names, sorted.
func (s *Store) Names() ([]string, error) {
	all, err := s.List()
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(all))
	for _, wf := range all {
		names = append(names, wf.Name)
	}
	return names, nil
}

// Delete removes one workflow; ErrNotFound if it does not exist.
func (s *Store) Delete(name string) error {
	normalized, ok := NormalizeWorkflowName(name)
	if !ok {
		return fmt.Errorf("%w: name", ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.loadAll()
	if err != nil {
		return err
	}
	kept := all[:0]
	found := false
	for _, wf := range all {
		if wf.Name == normalized {
			found = true
			continue
		}
		kept = append(kept, wf)
	}
	if !found {
		return ErrNotFound
	}
	return s.saveAll(kept)
}
