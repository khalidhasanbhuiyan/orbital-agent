package brain

import (
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"orbital-agent/internal/security"
	"orbital-agent/internal/system"
)

// PlanStep represents a single step inside an Astra-style multi-step execution.
type PlanStep struct {
	Index            int    `json:"index"`
	Action           string `json:"action"` // open, type, hotkey, click, scroll, media, screenshot, stats, windows, lock, shell, muse, reply
	Label            string `json:"label"`
	LabelBN          string `json:"labelBn"`
	Target           string `json:"target,omitempty"`
	Text             string `json:"text,omitempty"`
	RequiresApproval bool   `json:"requiresApproval,omitempty"`
	Status           string `json:"status"` // pending, running, done, needs_confirm, cancelled, failed
	Output           string `json:"output,omitempty"`
	// Outcome: succeeded|failed|unknown (uncertainty state; a
	// dispatched-but-unverified step is "unknown", never "done"
	// in the verified sense — see ActionReceipt).
	Outcome string `json:"outcome,omitempty"`
	// Click fidelity: button/double survive approval (fastcmd
	// double/right click must not degrade to a left click).
	Button      string `json:"button,omitempty"` // left|right|middle
	DoubleClick bool   `json:"doubleClick,omitempty"`
	// Target Lock: independently observed element identity +
	// fingerprint, re-resolved before the click fires.
	Fingerprint string `json:"fingerprint,omitempty"`
	Grounding   string `json:"grounding,omitempty"` // uia|vision|ask|direct
	LockName    string `json:"lockName,omitempty"`
	LockType    string `json:"lockType,omitempty"`
	LockX       int    `json:"lockX,omitempty"`
	LockY       int    `json:"lockY,omitempty"`
	LockW       int    `json:"lockW,omitempty"`
	LockH       int    `json:"lockH,omitempty"`
	// Fallbacks: alternative method chains tried in order if this step
	// fails (easy method first, then search/settings/keyboard).
	Fallbacks [][]PlanStep `json:"-"`
}

// Response is returned by Orbital's built-in brain.
type Response struct {
	Reply          string          `json:"reply"`
	Language       string          `json:"language"` // "en" or "bn"
	Engine         string          `json:"engine"`   // "orbital-builtin" or "ollama"
	Steps          []PlanStep      `json:"steps,omitempty"`
	Receipts       []ActionReceipt `json:"receipts,omitempty"`
	PendingConfirm *PlanStep       `json:"pendingConfirm,omitempty"`
	Remaining      []PlanStep      `json:"-"` // steps after PendingConfirm (plan continuation)
	NeedsApproval  bool            `json:"needsApproval,omitempty"`
	ApprovalID     string          `json:"approvalId,omitempty"`
	Description    string          `json:"description,omitempty"`
	DescriptionBN  string          `json:"descriptionBn,omitempty"`
	Consequence    string          `json:"consequence,omitempty"` // approval card: plain-language effect
	Reversible     *bool           `json:"reversible,omitempty"`  // approval card: can it be undone
	OpenView       string          `json:"openView,omitempty"`    // optional UI tab switch ("screen", "muse", "control")
	Provider       string          `json:"provider,omitempty"`    // AI Connect provider that answered, if any
	Model          string          `json:"model,omitempty"`       // model that answered, if any
	SpeakText      string          `json:"speakText"`
	Timestamp      string          `json:"timestamp"`
	PendingMuseID  string          `json:"pendingMuseId,omitempty"` // v6.7 queued for Muse, reply replaces placeholder
	MuseState      string          `json:"museState,omitempty"`     // connected|waiting|stopped
}

type MemoryItem struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

type Engine struct {
	mu         sync.Mutex
	planMu     sync.Mutex // v7.27 serialize plans: no interleaved steps
	history    []MemoryItem
	stopped    bool
	lastAction string
}

func New() *Engine {
	return &Engine{}
}

func (e *Engine) StopAll() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stopped = true
}

func (e *Engine) ResetStop() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stopped = false
}

func (e *Engine) isStopped() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stopped
}

func (e *Engine) remember(role, text string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.history = append(e.history, MemoryItem{Role: role, Text: text})
	if len(e.history) > 24 {
		e.history = e.history[len(e.history)-24:]
	}
}

// RememberTurn records one conversation turn (Brain v6 route
// shares the same history the v5 engine maintains).
func (e *Engine) RememberTurn(user, assistant string) {
	e.remember("user", user)
	if assistant != "" {
		e.remember("assistant", assistant)
	}
}

// ClearHistory wipes stored conversation memory (chat history
// delete button). Live pending work elsewhere is untouched.
func (e *Engine) ClearHistory() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.history = nil
	e.lastAction = ""
}

func (e *Engine) History() []MemoryItem {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]MemoryItem, len(e.history))
	copy(out, e.history)
	return out
}

// ContainsBangla detects Bangla Unicode script (U+0980..U+09FF).
func ContainsBangla(s string) bool {
	for _, r := range s {
		if r >= 0x0980 && r <= 0x09FF {
			return true
		}
	}
	return false
}

// DetectLanguage chooses reply language from input + user preference.
func DetectLanguage(input, preferred string) string {
	if ContainsBangla(input) {
		return "bn"
	}
	low := strings.ToLower(input)
	banglishHints := []string{"kholo", "nao", "barao", "komao", "koto", "koro", "kemon", "acho", "ami", "tumi", "shomoy", "bondho", "dekhau", "dekhao"}
	for _, h := range banglishHints {
		if strings.Contains(" "+low+" ", " "+h+" ") {
			return "bn"
		}
	}
	if preferred == "bn" {
		return "bn"
	}
	return "en"
}

// RemoteResult is one AI Connect attempt. Attempted=false means no
// provider is selected/connected (fall back locally, silently).
// Attempted=true with ErrEN/ErrBN set means the provider WAS asked
// and failed (credits/model/network) — surface that in the reply
// language, never pretend, never always-Bangla.
type RemoteResult struct {
	Reply     string
	Provider  string
	Model     string
	ErrEN     string
	ErrBN     string
	Attempted bool
}

type ProcessOptions struct {
	Language           string
	SafeMode           bool
	GuideMode          bool // show-only: plan is described/highlighted, never executed
	ReadOnlyMode       bool // v7.27: observe/answer only, mutating steps blocked
	AskEveryTime       bool // v7.27 safety: approve every mutating step
	DualCheck          bool // v7.27 second verifier; disagreement -> approval
	BackgroundMode     bool // v7.27 pointer restored after actions
	OneActionReobserve bool // Arena P0: re-observe after each mutating action before the next
	UseLocalLLM        bool
	LocalLLMEndpoint   string
	LocalLLMModel      string
	CustomInstructions string
	// RemoteChat optionally asks a connected AI provider (text only;
	// remote AI can never approve/execute risky actions).
	RemoteChat func(systemPrompt, userText string) RemoteResult
	// BrainPlan: selected Orbital Brain package planner (exact-obedience).
	BrainPlan func(text string) ([]PlanStep, string)
	// RemoteSelected: another-AI brain (OpenRouter etc.) is the
	// selected brain. General questions/chat go to the provider;
	// only explicit imperative laptop commands run locally (v6.4).
	RemoteSelected bool
	// ExplicitUserCommand: the user themselves said this (local
	// chat/voice). An explicit close ("close browser") then needs
	// NO extra confirmation unless unsaved work may be lost.
	// Agent/provider-initiated plans leave this false and confirm.
	ExplicitUserCommand bool
}

// askProvider asks the selected AI provider. done=false means no
// provider was attempted (not selected/connected): fall back local.
func (e *Engine) askProvider(text, lang string, opts ProcessOptions, now string) (Response, bool) {
	sysPrompt := "You are Orbital Agent, a calm, concise laptop-control assistant. " +
		"Reply in the user's language (English/Bangla/Banglish). Keep it short. " +
		"You cannot approve or execute risky actions; local confirmation is required."
	if strings.TrimSpace(opts.CustomInstructions) != "" {
		sysPrompt += " User's custom instructions: " + opts.CustomInstructions
	}
	res := opts.RemoteChat(sysPrompt, text)
	if !res.Attempted {
		return Response{}, false
	}
	if strings.TrimSpace(res.Reply) != "" {
		e.remember("assistant", res.Reply)
		return Response{Reply: res.Reply, SpeakText: res.Reply, Language: lang,
			Engine: "ai-connect", Provider: res.Provider, Model: res.Model, Timestamp: now}, true
	}
	msg := res.ErrEN
	if lang == "bn" {
		msg = res.ErrBN
	}
	if msg == "" { // older providers may set only one language
		msg = res.ErrBN
		if lang == "bn" && res.ErrEN != "" {
			msg = res.ErrEN
		}
	}
	if msg == "" {
		if lang == "bn" {
			msg = "AI প্রোভাইডার উত্তর দেয়নি — Settings → AI Connect-এ Test চাপুন।"
		} else {
			msg = "The AI provider did not answer — press Test in Settings → AI Connect."
		}
	}
	e.remember("assistant", msg)
	return Response{Reply: msg, SpeakText: msg, Language: lang,
		Engine: "ai-connect", Provider: res.Provider, Model: res.Model, Timestamp: now}, true
}

// Process interprets a user message (EN, Bangla, or Banglish), plans steps,
// runs safe local laptop actions, and returns a natural spoken+chat response.
func (e *Engine) Process(input string, opts ProcessOptions) Response {
	// Stop latch: Process never clears a stop. Only explicit Resume does.
	text := strings.TrimSpace(input)
	lang := DetectLanguage(text, opts.Language)
	now := time.Now().Format(time.RFC3339)

	if e.isStopped() || system.IsStopped() {
		msg := "Stopped. Press Resume in Orbital to continue."
		if lang == "bn" {
			msg = "থামানো আছে। চালিয়ে যেতে Orbital-এ Resume চাপুন।"
		}
		return Response{Reply: msg, SpeakText: msg, Language: lang, Engine: "orbital-builtin", Timestamp: now}
	}
	if text == "" {
		msg := "Say or type a command — I am listening."
		if lang == "bn" {
			msg = "বলুন অথবা লিখুন — আমি শুনছি।"
		}
		return Response{Reply: msg, SpeakText: msg, Language: lang, Engine: "orbital-builtin", Timestamp: now}
	}

	e.remember("user", text)

	// Negation first (v7.0 R6): "don't close chrome" / "chrome
	// bondho koro na" never executes, whatever brain is selected.
	if negatedActionCommand(text) {
		msg := "Okay, I will not do that."
		if lang == "bn" {
			msg = "ঠিক আছে, করছি না।"
		}
		e.remember("assistant", msg)
		return Response{Reply: msg, SpeakText: msg, Language: lang, Engine: "orbital-builtin", Timestamp: now}
	}
	// v6.4 deterministic guards BEFORE any planner/provider:
	// close verb closes named window (never opens); polite explicit
	// request executes; question form never executes an action.
	if steps, ok := FindShowSteps(text); ok {
		return e.executePlan(steps, lang, opts, now)
	}
	if st, ok := CloseCommandStep(text); ok {
		return e.executePlan([]PlanStep{st}, lang, opts, now)
	}
	// v7.2: search (incl. lawful adult + private-window search) is a
	// normal full search in Orbital's own brain — no moral refusal,
	// no partial. Hard boundaries refuse plainly.
	if steps, refusal, ok := SearchCommand(text); ok {
		if refusal != "" {
			msg := pickBilingual(refusal, lang)
			e.remember("assistant", msg)
			return Response{Reply: msg, SpeakText: msg, Language: lang, Engine: "orbital-builtin", Timestamp: now}
		}
		return e.executePlan(steps, lang, opts, now)
	}
	// v6.5: browser action intent beats knowledge/settings.
	if st, ok := BrowserCommandStep(text); ok {
		return e.executePlan([]PlanStep{st}, lang, opts, now)
	}
	if steps, ok := ActionSteps(text); ok {
		return e.executePlan(ThinkSteps(text, steps), lang, opts, now)
	}
	if th := Think(text); th.Ask != "" && IsExplicitImperative(text) {
		e.remember("assistant", th.Ask)
		return Response{Reply: th.Ask, SpeakText: th.Ask, Language: lang, Engine: "orbital-builtin", Timestamp: now}
	}
	if st, ok := PoliteRequestStep(text); ok {
		return e.executePlan([]PlanStep{st}, lang, opts, now)
	}
	question := IsQuestionForm(text)
	if opts.RemoteSelected && opts.RemoteChat != nil &&
		(question || !IsExplicitImperative(text)) && !readOnlyQuestion(text) {
		// Other-AI brain selected: general question/chat -> provider.
		if resp, done := e.askProvider(text, lang, opts, now); done {
			return resp
		}
		// Provider not attempted (disconnected): fall through local.
	}
	if question && !readOnlyQuestion(text) {
		// Selected provider gets the question first (Attempted=false
		// when Orbital brain is selected -> local answer below).
		if opts.RemoteChat != nil {
			if resp, done := e.askProvider(text, lang, opts, now); done {
				return resp
			}
		}
		// Answer, never act: knowledge/chat reply.
		if kr := knowledgeReply(text); kr != "" {
			e.remember("assistant", kr)
			return Response{Reply: kr, SpeakText: kr, Language: lang, Engine: "orbital-brain-v3", Timestamp: now}
		}
		if ci := chatMatch(text); ci != "" && chatReplies[ci] != "" {
			reply := pickBilingual(chatReplies[ci], lang)
			e.remember("assistant", reply)
			return Response{Reply: reply, SpeakText: reply, Language: lang, Engine: "orbital-brain-v3", Timestamp: now}
		}
		if reply, ok := answerBuiltinKnowledge(text, lang); ok {
			e.remember("assistant", reply)
			return Response{Reply: reply, SpeakText: reply, Language: lang, Engine: "orbital-builtin", Timestamp: now}
		}
		// Capability questions get a direct answer, not an action.
		reply := "Yes — I can control this laptop: open and close apps, change settings, type, click, take screenshots and more. Tell me exactly what to do."
		if lang == "bn" {
			reply = "হ্যাঁ — আমি এই ল্যাপটপ নিয়ন্ত্রণ করতে পারি: অ্যাপ খোলা/বন্ধ, সেটিংস, টাইপ, ক্লিক, স্ক্রিনশটসহ অনেক কিছু। ঠিক কী করতে হবে বলুন।"
		}
		e.remember("assistant", reply)
		return Response{Reply: reply, SpeakText: reply, Language: lang, Engine: "orbital-builtin", Timestamp: now}
	}

	brainAsk := ""
	if opts.BrainPlan != nil {
		steps, ask := opts.BrainPlan(text)
		if len(steps) > 0 {
			// Exact-obedience local intent: execute locally, never remote.
			return e.executePlan(steps, lang, opts, now)
		}
		// Unknown/general ("who are you?"): do NOT stop at clarify when a
		// connected AI provider is selected — it gets the question below.
		brainAsk = ask
	}
	steps := Plan(text)
	if len(steps) > 0 {
		return e.executePlan(steps, lang, opts, now)
	}
	if res, ok := tryMath(strings.ToLower(text)); ok {
		reply := "The answer is " + res + "."
		if lang == "bn" {
			reply = "ফলাফল হলো " + res + "।"
		}
		e.remember("assistant", reply)
		return Response{Reply: reply, SpeakText: reply, Language: lang, Engine: "orbital-builtin", Timestamp: now}
	}
	if opts.BrainPlan == nil {
		// Built-in Orbital Brain v3 (201 intents, conversational + deep Windows, fuzzy EN/Bangla/Banglish).
		if bs, ask := DefaultBrainPlan(text); len(bs) > 0 {
			return e.executePlan(bs, lang, opts, now)
		} else if brainAsk == "" {
			brainAsk = ask
		}
	}

	if opts.RemoteChat != nil {
		if resp, done := e.askProvider(text, lang, opts, now); done {
			return resp
		}
	}

	// Conversational / basic Q&A built-in brain BEFORE any clarify:
	// normal questions ("hi", "who are you", GK) get normal answers,
	// never "please clarify" (Brain v3).
	if reply, ok := answerBuiltinKnowledge(text, lang); ok {
		e.remember("assistant", reply)
		return Response{
			Reply:     reply,
			SpeakText: reply,
			Language:  lang,
			Engine:    "orbital-builtin",
			Timestamp: now,
		}
	}

	// No provider selected: selected Brain package clarify, if any.
	if brainAsk != "" {
		e.remember("assistant", brainAsk)
		return Response{Reply: brainAsk, SpeakText: brainAsk, Language: lang, Engine: "orbital-brain-v3", Timestamp: now}
	}

	// Optional zero-API-key local Ollama model if running on user's laptop
	if opts.UseLocalLLM {
		st := system.SafeStats()
		screenInfo := fmt.Sprintf("OS=%s, RAM=%.0f%%, ActiveWindow=%q", st.OS, st.MemoryPercent, st.ActiveWindow)
		if reply, ok := AskLocalLLM(opts.LocalLLMEndpoint, opts.LocalLLMModel, text, lang, screenInfo, opts.CustomInstructions); ok {
			e.remember("assistant", reply)
			return Response{
				Reply:     reply,
				SpeakText: reply,
				Language:  lang,
				Engine:    "ollama",
				Timestamp: now,
			}
		}
	}

	// Friendly fallback explaining available offline abilities
	var reply string
	if lang == "bn" {
		reply = "আমি বুঝেছি: \"" + text + "\"। আমার বিল্ট-ইন অফলাইন ব্রেন দিয়ে আমি অ্যাপ খুলতে, স্ক্রিন দেখতে, স্ক্রিনশট নিতে, বাংলা/ইংরেজি টাইপ করতে, ভলিউম বাড়াতে/কমাতে, সার্চ করতে এবং সিস্টেম স্ট্যাটাস জানাতে পারি। যেমন বলুন: \"নোটপ্যাড খোলো\", \"স্ক্রিনশট নাও\", বা \"ব্যাটারি কত?\""
	} else {
		reply = "I heard: \"" + text + "\". With my built-in offline brain (no API key needed), I can open apps, watch your live screen, take screenshots, type English/Bangla text, control volume & windows, search the web, check battery/RAM, and run approved commands. Try: \"open notepad and type hello\", \"take a screenshot\", or \"check battery\"."
	}
	e.remember("assistant", reply)
	return Response{
		Reply:     reply,
		SpeakText: reply,
		Language:  lang,
		Engine:    "orbital-builtin",
		Timestamp: now,
	}
}

// --- v7.28.12 Opensky batch safety: truncate + repeat loop --------

// staleCoordinateClick: a click planned from an earlier screenshot
// with no Target Lock re-resolve. Manual-GUI steps (Grounding
// "manual", e.g. find-and-show search-box click in a window the
// plan itself just opened) are exempt: they are planned navigation,
// not stale coordinates.
func staleCoordinateClick(st PlanStep) bool {
	if st.Action != "click" && st.Action != "click_at" {
		return false
	}
	return st.LockName == "" && st.Fingerprint == "" && st.Grounding != "manual"
}

func mutatingStep(st PlanStep) bool {
	switch st.Action {
	case "reply", "screenshot", "view_screen", "stats", "windows", "wait":
		return false
	}
	return true
}

// batchTruncateAt reports whether step i is a stale-coordinate click
// after a mutating step with no fresh screenshot/look in between
// (Opensky nextLook): the screen changed, so the planned coordinates
// can no longer be trusted — stop and look again instead of
// clicking blind.
func batchTruncateAt(steps []PlanStep, i int) bool {
	if i <= 0 || !staleCoordinateClick(steps[i]) {
		return false
	}
	for j := i - 1; j >= 0; j-- {
		if steps[j].Status != "done" {
			continue
		}
		if steps[j].Action == "screenshot" || steps[j].Action == "view_screen" {
			return false // fresh look since the mutation
		}
		if mutatingStep(steps[j]) {
			return true
		}
	}
	return false
}

// repeatLoopAt detects the same action on the same/nearby target
// three times in a row (Opensky repeats()): a stuck loop, not
// progress. Scroll/wait/reply are exempt (repeating them is normal).
func repeatLoopAt(steps []PlanStep, i int) bool {
	if i < 2 {
		return false
	}
	cur := steps[i]
	switch cur.Action {
	case "scroll", "wait", "reply", "screenshot", "view_screen":
		return false
	}
	same := func(a, b PlanStep) bool {
		if a.Action != b.Action || a.Status != "done" {
			return false
		}
		if a.Action == "click" || a.Action == "click_at" {
			var ax, ay, bx, by float64
			if _, err := fmt.Sscanf(a.Target, "%f,%f", &ax, &ay); err != nil {
				return a.Target == b.Target
			}
			if _, err := fmt.Sscanf(b.Target, "%f,%f", &bx, &by); err != nil {
				return false
			}
			dx, dy := ax-bx, ay-by
			if dx < 0 {
				dx = -dx
			}
			if dy < 0 {
				dy = -dy
			}
			return dx <= 0.02 && dy <= 0.02
		}
		return a.Target == b.Target && a.Text == b.Text
	}
	return same(steps[i-1], cur) && same(steps[i-2], cur)
}

func (e *Engine) executePlan(steps []PlanStep, lang string, opts ProcessOptions, now string) Response {
	e.planMu.Lock()
	defer e.planMu.Unlock()
	var summaries []string
	openView := ""
	var pending *PlanStep
	var remaining []PlanStep
	var receipts []ActionReceipt

	if opts.ReadOnlyMode {
		for i := range steps {
			steps[i].Index = i + 1
			if steps[i].Action == "reply" {
				steps[i].Status = "done"
				summaries = append(summaries, pickBilingual(steps[i].Text, lang))
				continue
			}
			if ReadOnlyStep(steps[i]) && ValidateStep(steps[i]) == nil && !e.isStopped() && !system.IsStopped() {
				res, view := runStep(&steps[i], lang)
				if view != "" {
					openView = view
				}
				steps[i].Status = "done"
				steps[i].Outcome = res.FinalizeOutcome().Outcome
				receipts = append(receipts, ReceiptFor(steps[i], res))
				if lang == "bn" && res.MessageBN != "" {
					summaries = append(summaries, res.MessageBN)
				} else {
					summaries = append(summaries, res.Message)
				}
				continue
			}
			steps[i].Status = "blocked"
			steps[i].Outcome = system.OutcomeFailed
			receipts = append(receipts, ReceiptFor(steps[i], system.ActionResult{
				OK: false, Action: steps[i].Action, Outcome: system.OutcomeFailed,
				Message: "Read-only mode: not done."}))
			if lang == "bn" {
				summaries = append(summaries, "রিড-অনলি মোড: কাজটা করিনি — "+steps[i].LabelBN)
			} else {
				summaries = append(summaries, "Read-only mode: not done — "+steps[i].Label)
			}
		}
		reply := strings.Join(summaries, " ")
		e.remember("assistant", reply)
		return Response{Reply: reply, SpeakText: reply, Language: lang, Engine: "orbital-builtin", Steps: steps, Receipts: receipts, OpenView: openView, Timestamp: now}
	}
	if opts.GuideMode {
		// Guide: read-only steps run; mutating steps show-only per-step
		// Bangla overlay text, never executed, no approval card.
		for i := range steps {
			if e.isStopped() || system.IsStopped() {
				for j := i; j < len(steps); j++ {
					steps[j].Status = "cancelled"
				}
				break
			}
			steps[i].Index = i + 1
			if steps[i].Action == "reply" {
				steps[i].Status = "done"
				summaries = append(summaries, pickBilingual(steps[i].Text, lang))
				continue
			}
			if ReadOnlyStep(steps[i]) && ValidateStep(steps[i]) == nil {
				res, view := runStep(&steps[i], lang)
				if view != "" {
					openView = view
				}
				steps[i].Status = "done"
				steps[i].Outcome = res.FinalizeOutcome().Outcome
				receipts = append(receipts, ReceiptFor(steps[i], res))
				if lang == "bn" && res.MessageBN != "" {
					summaries = append(summaries, res.MessageBN)
				} else {
					summaries = append(summaries, res.Message)
				}
				continue
			}
			steps[i].Status = "guide"
			steps[i].Outcome = system.OutcomeFailed
			receipts = append(receipts, ReceiptFor(steps[i], system.ActionResult{
				OK: false, Action: steps[i].Action, Outcome: system.OutcomeFailed,
				Message: "Guide mode: showing only, not executed."}))
			if lang == "bn" {
				summaries = append(summaries, GuideTextBN(steps[i]))
			} else {
				summaries = append(summaries, GuideTextEN(steps[i]))
			}
		}
		reply := strings.Join(summaries, " ")
		e.remember("assistant", reply)
		return Response{
			Reply: reply, SpeakText: reply, Language: lang,
			Engine: "orbital-builtin", Steps: steps, Receipts: receipts, Timestamp: now,
		}
	}

	for i := range steps {
		// Stop between steps: exact sequential plan, nothing extra.
		if e.isStopped() || system.IsStopped() {
			for j := i; j < len(steps); j++ {
				steps[j].Status = "cancelled"
				steps[j].Index = j + 1
			}
			if lang == "bn" {
				summaries = append(summaries, "থামানো হয়েছে। বাকি ধাপ করা হয়নি।")
			} else {
				summaries = append(summaries, "Stopped. Remaining steps were not done.")
			}
			break
		}

		if batchTruncateAt(steps, i) || repeatLoopAt(steps, i) {
			// Opensky batch safety: never click stale coordinates
			// after the screen changed, and never loop the same
			// action forever. Stop here; a fresh screenshot/look
			// decides the next step.
			for j := i; j < len(steps); j++ {
				steps[j].Status = "cancelled"
				steps[j].Index = j + 1
			}
			if repeatLoopAt(steps, i) {
				if lang == "bn" {
					summaries = append(summaries, "একই কাজ বারবার হচ্ছে, তাই থামলাম — স্ক্রিন দেখে আবার বলো।")
				} else {
					summaries = append(summaries, "Same action kept repeating, so I stopped — look at the screen and tell me again.")
				}
			} else if lang == "bn" {
				summaries = append(summaries, "স্ক্রিন বদলে গেছে, তাই পুরনো জায়গায় ক্লিক করিনি — নতুন স্ক্রিনশট দেখে আবার বলো।")
			} else {
				summaries = append(summaries, "Screen changed after the last action, so I did not click the old spot — fresh screenshot first, then tell me again.")
			}
			break
		}
		steps[i].Index = i + 1
		if steps[i].Action == "reply" {
			if steps[i].RequiresApproval {
				// Risky describe-only step: never an approval card, never done.
				steps[i].Status = "failed"
				summaries = append(summaries, pickBilingual(steps[i].Text, lang))
				continue
			}
			steps[i].Status = "done"
			summaries = append(summaries, pickBilingual(steps[i].Text, lang))
			continue
		}
		if err := ValidateStep(steps[i]); err != nil {
			// Non-executable (reply/unknown/invalid): NEVER an approval card.
			steps[i].Status = "failed"
			if lang == "bn" {
				summaries = append(summaries, "এই কাজটা সরাসরি করতে পারি না: "+steps[i].LabelBN)
			} else {
				summaries = append(summaries, "I cannot do that directly: "+steps[i].Label)
			}
			continue
		}
		// Ground clicks first (UIA Target Lock > vision > ask);
		// the observed element name floors the tier.
		prevShot := i > 0 && steps[i-1].Action == "screenshot" && steps[i-1].Status == "done"
		lockTier := lockClickStep(&steps[i], prevShot)
		tier, _ := security.Classify(steps[i].Action, stepTargetText(steps[i]))
		if lockTier > tier {
			tier = lockTier
		}
		// v7.21 (Safin design): user explicitly saying "close
		// browser" is the confirmation — no extra card. Ask
		// specifically only when unsaved work may be lost.
		// Agent-initiated close still confirms via the tier rule.
		// BUT explicitClose bypasses only the tier/Safe rule: it
		// never bypasses Ask-every-time, DualCheck, Tier 3 or the
		// hard floor (security audit).
		explicitClose := opts.ExplicitUserCommand && IsCloseStep(steps[i]) &&
			!UnsavedWorkRisk(system.SafeStats().ActiveWindow)
		dualDisagree := opts.SafeMode && opts.DualCheck && !ReadOnlyStep(steps[i]) && DualCheckStep(steps[i], tier) != ""
		askAll := opts.SafeMode && opts.AskEveryTime && !ReadOnlyStep(steps[i]) && tier >= 2 // Safe OFF: no cards except floor
		tierRule := security.NeedsApprovalFor(steps[i].Action, stepTargetText(steps[i]), tier, steps[i].RequiresApproval, opts.SafeMode)
		if explicitClose && tier < 3 && !security.FloorApproval(steps[i].Action, stepTargetText(steps[i])) {
			tierRule = false
		}
		if askAll || dualDisagree || tierRule {
			steps[i].Status = "needs_confirm"
			cp := steps[i]
			pending = &cp
			if i+1 < len(steps) {
				remaining = append([]PlanStep(nil), steps[i+1:]...)
			}
			if lang == "bn" {
				summaries = append(summaries, fmt.Sprintf("নিরাপত্তার জন্য নিশ্চিতকরণ প্রয়োজন: %s", steps[i].LabelBN))
			} else {
				summaries = append(summaries, fmt.Sprintf("Confirmation needed: %s", steps[i].Label))
			}
			break
		}

		steps[i].Status = "running"
		res, view := runStep(&steps[i], lang)
		if view != "" {
			openView = view
		}
		if res.OK {
			steps[i].Status = "done"
			steps[i].Output = res.Output
		} else {
			steps[i].Status = "failed"
			steps[i].Output = res.Output
		}
		if res.Outcome == system.OutcomeFailed && len(steps[i].Fallbacks) > 0 {
			// Easy method failed: try alternative chains in order,
			// verify each, report which method worked.
			for ci, chain := range steps[i].Fallbacks {
				chainOK := true
				for _, fs := range chain {
					if e.isStopped() || system.IsStopped() || ValidateStep(fs) != nil {
						chainOK = false
						break
					}
					// Fallback steps pass the SAME gate as primary
					// steps: Ask-every-time and DualCheck included.
					// A fallback needing approval becomes the
					// pending step instead of running silently or
					// being silently dropped.
					fstep := fs
					lockTier := lockClickStep(&fstep, false)
					t, _ := security.Classify(fstep.Action, stepTargetText(fstep))
					if lockTier > t {
						t = lockTier
					}
					dual := opts.SafeMode && opts.DualCheck && !ReadOnlyStep(fstep) && t >= 2 && DualCheckStep(fstep, t) != ""
					ask := opts.SafeMode && opts.AskEveryTime && !ReadOnlyStep(fstep) && t >= 2
					if ask || dual || security.NeedsApprovalFor(fstep.Action, stepTargetText(fstep), t, fstep.RequiresApproval, opts.SafeMode) {
						fstep.Status = "needs_confirm"
						fstep.Index = steps[i].Index
						cp := fstep
						pending = &cp
						if i+1 < len(steps) {
							remaining = append([]PlanStep(nil), steps[i+1:]...)
						}
						if lang == "bn" {
							summaries = append(summaries, "বিকল্প পদ্ধতির জন্য নিশ্চিতকরণ প্রয়োজন: "+fstep.LabelBN)
						} else {
							summaries = append(summaries, "Confirmation needed for fallback method: "+fstep.Label)
						}
						chainOK = false
						break
					}
					fres, fview := runStep(&fstep, lang)
					if fview != "" {
						openView = fview
					}
					if fres.Outcome == system.OutcomeFailed {
						chainOK = false
						break
					}
					res = fres
				}
				if chainOK {
					steps[i].Status = "done"
					if lang == "bn" {
						summaries = append(summaries, fmt.Sprintf("প্রথম পদ্ধতিতে হয়নি, বিকল্প পদ্ধতি %d-এ হয়েছে: %s", ci+1, res.MessageBN))
					} else {
						summaries = append(summaries, fmt.Sprintf("First method failed; fallback method %d worked: %s", ci+1, res.Message))
					}
					break
				}
			}
			if pending != nil {
				steps[i].Status = "needs_confirm"
				steps[i].Outcome = system.OutcomeUnknown
				receipts = append(receipts, ReceiptFor(steps[i], res))
				break
			}
			if steps[i].Status == "done" {
				// fall through to receipt/re-observe below
			} else {
				res.OK = false
				steps[i].Status = "failed"
				if lang == "bn" {
					summaries = append(summaries, "সব পদ্ধতি চেষ্টা করেও হয়নি: "+steps[i].LabelBN)
				} else {
					summaries = append(summaries, "Tried all methods, still failed: "+steps[i].Label)
				}
			}
		} else if lang == "bn" && res.MessageBN != "" {
			summaries = append(summaries, res.MessageBN)
		} else {
			summaries = append(summaries, res.Message)
		}

		if shouldRetryStep(steps[i], res, e.isStopped() || system.IsStopped()) {
			// Retry once, only a known-failed idempotent step
			// (open/focus-window/screenshot/reply). Unknown-outcome
			// dispatch (click/type/hotkey/scroll/media) is never
			// retried: it may already have acted (Arena audit).
			// The old discarded screenshot check is gone.
			for waited := 0; waited < 900 && !e.isStopped() && !system.IsStopped(); waited += 50 {
				time.Sleep(50 * time.Millisecond)
			}
			var res2 system.ActionResult
			var view2 string
			if e.isStopped() || system.IsStopped() {
				res2 = system.ActionResult{OK: false, Action: steps[i].Action,
					Outcome: system.OutcomeFailed, Message: "Stopped by user."}
			} else {
				res2, view2 = runStep(&steps[i], lang)
			}
			if view2 != "" {
				openView = view2
			}
			if res2.OK {
				steps[i].Status = "done"
				steps[i].Output = res2.Output
				res = res2
				summaries = append(summaries, "Check kore retry-te hoyeche: "+steps[i].Label)
			} else {
				summaries = append(summaries, "Retry koreo holo na, confused — tumi instruction dao, sei onujayi korbo. / Still failed after retry; tell me how to continue.")
			}
		}
		// Action Receipt + one-action-re-observe: record the
		// honest outcome, then re-observe before any next action.
		steps[i].Outcome = res.FinalizeOutcome().Outcome
		receipt := ReceiptFor(steps[i], res)
		if !ReadOnlyStep(steps[i]) && (opts.OneActionReobserve || receipt.Outcome == system.OutcomeUnknown) {
			receipt.Reobserved = true
			receipt.ActiveWindow = system.SafeStats().ActiveWindow
			receipt.Verified = VerifyReceipt(receipt)
		}
		receipts = append(receipts, receipt)
		if !res.OK {
			// Abort the rest of the plan on failure instead of
			// blindly continuing (e.g. typing into the wrong window).
			for j := i + 1; j < len(steps); j++ {
				steps[j].Status = "cancelled"
			}
			break
		}
		if i < len(steps)-1 && steps[i].Action == "open" {
			// Focus wait, interruptible by Stop between steps.
			for waited := 0; waited < 650 && !e.isStopped() && !system.IsStopped(); waited += 50 {
				time.Sleep(50 * time.Millisecond)
			}
		}
	}

	reply := strings.Join(summaries, " ")
	e.remember("assistant", reply)
	return Response{
		Reply:          reply,
		SpeakText:      reply,
		Language:       lang,
		Engine:         "orbital-builtin",
		Steps:          steps,
		Receipts:       receipts,
		PendingConfirm: pending,
		Remaining:      remaining,
		OpenView:       openView,
		Timestamp:      now,
	}
}

// ContinuePlan runs the steps remaining after an approved step, with the
// same approval/abort rules. Guide/Stop are rechecked by the caller and
// inside executePlan via isStopped.
func (e *Engine) ContinuePlan(steps []PlanStep, lang string, opts ProcessOptions) Response {
	return e.executePlan(steps, lang, opts, time.Now().Format(time.RFC3339))
}

// shouldRetryStep is the brain retry gate: only a known-failed
// (Outcome=failed, never unknown) idempotent step may retry, and
// never after Stop. Allowlist: open, window (focus), screenshot,
// reply. Scroll is deliberately excluded.
func shouldRetryStep(step PlanStep, res system.ActionResult, stopped bool) bool {
	if stopped || res.Outcome != system.OutcomeFailed {
		return false
	}
	switch step.Action {
	case "open", "window", "screenshot", "reply":
		return true
	}
	return false
}

// runStep executes one step and finalizes its honest Outcome.
func runStep(step *PlanStep, lang string) (system.ActionResult, string) {
	res, view := runStepRaw(step, lang)
	if res.Action == "" {
		res.Action = step.Action
	}
	return res.FinalizeOutcome(), view
}

func runStepRaw(step *PlanStep, lang string) (system.ActionResult, string) {
	switch step.Action {
	case "open":
		return system.OpenTarget(step.Target), ""
	case "type":
		return system.TypeText(step.Text), ""
	case "hotkey":
		return system.PressHotkey(step.Target), ""
	case "scroll":
		delta := -480
		if step.Target == "up" {
			delta = 480
		}
		return system.Scroll(delta), ""
	case "media":
		return system.MediaKey(step.Target), ""
	case "screenshot":
		path, err := system.SaveScreenshotSafe()
		if err != nil {
			return system.ActionResult{OK: false, Action: "screenshot", Message: "Screenshot failed: " + err.Error(), MessageBN: "স্ক্রিনশট ব্যর্থ হয়েছে"}, ""
		}
		return system.ActionResult{
			OK:        true,
			Action:    "screenshot",
			Message:   "Screenshot saved to " + path,
			MessageBN: "স্ক্রিনশট সংরক্ষণ করা হয়েছে: " + path,
			Output:    path,
		}, "screen"
	case "view_screen":
		return system.ActionResult{
			OK:        true,
			Action:    "view_screen",
			Message:   "Opening live screen feed.",
			MessageBN: "লাইভ স্ক্রিন ফিড চালু করছি।",
		}, "screen"
	case "muse":
		return system.ActionResult{
			OK:        true,
			Action:    "muse",
			Message:   "Opening Muse one-click connect panel.",
			MessageBN: "Muse ওয়ান-ক্লিক কানেক্ট প্যানেল খুলছি।",
		}, "muse"
	case "stats":
		st := system.SafeStats()
		batt := "N/A"
		battBN := "উপলব্ধ নয়"
		if st.BatteryPercent >= 0 {
			state := ""
			stateBN := ""
			if st.Charging {
				state = " (charging)"
				stateBN = " (চার্জ হচ্ছে)"
			}
			batt = fmt.Sprintf("%d%%%s", st.BatteryPercent, state)
			battBN = fmt.Sprintf("%d%%%s", st.BatteryPercent, stateBN)
		}
		en := fmt.Sprintf("System healthy on %s (%s). RAM: %.0f%% (%d/%d MB). Battery: %s. Screen: %dx%d.",
			st.OS, st.Arch, st.MemoryPercent, st.MemoryUsedMB, st.MemoryTotalMB, batt, st.ScreenWidth, st.ScreenHeight)
		bn := fmt.Sprintf("সিস্টেম (%s) ঠিক আছে। র‍্যাম: %.0f%% (%d/%d MB)। ব্যাটারি: %s। স্ক্রিন: %dx%d।",
			st.OS, st.MemoryPercent, st.MemoryUsedMB, st.MemoryTotalMB, battBN, st.ScreenWidth, st.ScreenHeight)
		return system.ActionResult{OK: true, Action: "stats", Message: en, MessageBN: bn}, ""
	case "windows":
		wins := system.SafeWindows()
		if len(wins) == 0 {
			return system.ActionResult{OK: true, Action: "windows", Message: "No visible windows found.", MessageBN: "কোনো দৃশ্যমান উইন্ডো পাওয়া যায়নি।"}, ""
		}
		names := make([]string, 0, len(wins))
		for i, w := range wins {
			if i >= 6 {
				break
			}
			names = append(names, w.Title)
		}
		list := strings.Join(names, ", ")
		return system.ActionResult{
			OK:        true,
			Action:    "windows",
			Message:   fmt.Sprintf("Found %d open windows: %s.", len(wins), list),
			MessageBN: fmt.Sprintf("%d টি খোলা উইন্ডো: %s।", len(wins), list),
			Output:    list,
		}, "control"
	case "close_app":
		for _, w := range system.SafeWindows() {
			if strings.Contains(strings.ToLower(w.Title), strings.ToLower(step.Target)) {
				return system.ControlWindow(w.Handle, "close"), ""
			}
		}
		return system.ActionResult{OK: false, Action: "close_app", Message: "No open window found for " + step.Target + ".", MessageBN: step.Target + "-এর খোলা উইন্ডো পাইনি।"}, ""
	case "lock":
		return system.LockScreen(), ""
	case "shell":
		return system.RunShell(step.Target), ""
	case "wait":
		ms := 1000
		fmt.Sscanf(step.Target, "%d", &ms)
		if ms < 0 {
			ms = 0
		}
		if ms > 15000 {
			ms = 15000
		}
		// Interruptible by Stop: poll the latch instead of one
		// uninterruptible sleep (Arena audit).
		for waited := 0; waited < ms; waited += 25 {
			if system.IsStopped() {
				return system.ActionResult{OK: false, Action: "wait", Outcome: system.OutcomeFailed,
					Message: "Wait interrupted by Stop.", MessageBN: "থামানো হয়েছে, অপেক্ষা বন্ধ।"}, ""
			}
			stepMs := 25
			if ms-waited < stepMs {
				stepMs = ms - waited
			}
			time.Sleep(time.Duration(stepMs) * time.Millisecond)
		}
		return system.ActionResult{OK: true, Action: "wait", Message: "Waited.", MessageBN: "অপেক্ষা করেছি।"}, ""
	case "click_at":
		var fx, fy float64
		if _, err := fmt.Sscanf(step.Target, "%f,%f", &fx, &fy); err != nil || fx < 0 || fx > 1 || fy < 0 || fy > 1 {
			return system.ActionResult{OK: false, Action: "click_at", Message: "Bad click target.", MessageBN: "ক্লিকের জায়গা ঠিক নেই।"}, ""
		}
		st := system.SafeStats()
		x := int(fx * float64(st.ScreenWidth))
		y := int(fy * float64(st.ScreenHeight))
		// Target Lock re-resolve: a locked element must still be
		// the same control (name/type/overlap) on a fresh UIA
		// enumeration; click its fresh centre, never stale
		// coordinates. Screen changed = no click.
		if step.LockName != "" || step.LockType != "" {
			orig := system.UIElement{Name: step.LockName, ControlType: step.LockType,
				X: step.LockX, Y: step.LockY, W: step.LockW, H: step.LockH}
			fresh, err := system.ForegroundElements()
			el, ok := system.RecheckElementFresh(orig, fresh)
			if err != nil || !ok {
				return system.ActionResult{OK: false, Action: "click_at", Outcome: system.OutcomeFailed,
					Message:   "The screen changed, so I did not click the locked target.",
					MessageBN: "স্ক্রিন বদলে গেছে, তাই ক্লিক করিনি।"}, ""
			}
			x, y = el.Center()
		}
		if x < 1 {
			x = 1
		}
		if y < 1 {
			y = 1
		}
		btn := strings.ToLower(strings.TrimSpace(step.Button))
		if btn == "" {
			btn = "left"
		}
		return system.ClickAt(x, y, btn, step.DoubleClick), ""
	case "window":
		return runWindowStep(step), ""
	case "clipboard":
		text := step.Text
		if text == "" {
			text = step.Target
		}
		if err := system.SetClipboard(text); err != nil {
			return system.ActionResult{OK: false, Action: "clipboard", Message: "Clipboard failed: " + err.Error(), MessageBN: "ক্লিপবোর্ডে রাখা যায়নি।"}, ""
		}
		if got := system.GetClipboard(); got != "" && got != text {
			return system.ActionResult{OK: false, Action: "clipboard", Message: "Clipboard did not verify.", MessageBN: "ক্লিপবোর্ড নিশ্চিত হয়নি।"}, ""
		}
		return system.ActionResult{OK: true, Action: "clipboard", Message: "Saved to clipboard (paste with Ctrl+V).", MessageBN: "ক্লিপবোর্ডে রাখা হয়েছে (Ctrl+V দিয়ে পেস্ট করুন)।"}, ""
	case "click":
		// Coordinates only; a named element needs vision grounding,
		// never a blind guess.
		cp := *step
		cp.Action = "click_at"
		if ValidateStep(cp) != nil {
			return system.ActionResult{OK: false, Action: "click", Message: "I need to see the screen to click \"" + step.Target + "\" — turn on Live or ask Muse.", MessageBN: "ক্লিক করতে স্ক্রিন দেখা দরকার — Live চালু করুন বা Muse-কে বলুন।"}, ""
		}
		return runStep(&cp, lang)
	default:
		return system.ActionResult{OK: false, Action: step.Action, Message: "Unsupported step", MessageBN: "অসমর্থিত ধাপ"}, ""
	}
}

// runWindowStep: v6 switch_window / provider window steps. Target is
// a window-title substring (focus), optionally prefixed with
// minimize/maximize/close/focus. Bare action words act on the
// foreground window via hotkey.
func runWindowStep(step *PlanStep) system.ActionResult {
	target := strings.TrimSpace(step.Target)
	action := "focus"
	low := strings.ToLower(target)
	for _, a := range []string{"focus", "minimize", "maximize", "close", "restore"} {
		if low == a {
			switch a {
			case "minimize":
				return system.PressHotkey("win+down")
			case "maximize":
				return system.PressHotkey("win+up")
			case "close":
				return system.PressHotkey("alt+f4")
			default:
				return system.ActionResult{OK: false, Action: "window", Message: "Which window should I focus? Name it.", MessageBN: "কোন উইন্ডো সামনে আনব? নাম বলুন।"}
			}
		}
		if strings.HasPrefix(low, a+" ") {
			action = a
			target = strings.TrimSpace(target[len(a):])
			break
		}
	}
	if target == "" {
		return system.ActionResult{OK: false, Action: "window", Message: "Which window? Name it.", MessageBN: "কোন উইন্ডো? নাম বলুন।"}
	}
	for _, w := range system.SafeWindows() {
		if strings.Contains(strings.ToLower(w.Title), strings.ToLower(target)) {
			res := system.ControlWindow(w.Handle, action)
			if res.OK && action == "focus" {
				res.Message = "Switched to " + w.Title + "."
				res.MessageBN = w.Title + "-এ গেছি।"
			}
			return res
		}
	}
	return system.ActionResult{OK: false, Action: "window", Message: "No open window matching \"" + target + "\".", MessageBN: "\"" + target + "\" নামে খোলা উইন্ডো পাইনি।"}
}

// Plan breaks a bilingual prompt (including compound multi-step commands) into executable steps.
var negationPhrases = []string{
	"don't ", "don’t ", "do not ", "dont ", "never ", "no need to ", "stop ",
	"not open", "not close",
	"করো না", "করবেন না", "খুলো না", "খুলবেন না", "চালাও না", "দিও না", "korona", "koro na", "khulo na",
	"bondho koro na", "bondho korona", "bondho korbe na", "khulte hobe na",
	"বন্ধ করো না", "বন্ধ কোরো না", "বন্ধ করবেন না", "বন্ধ করতে হবে না", "খুলতে হবে না",
}

func isNegated(low string) bool {
	for _, n := range negationPhrases {
		if strings.Contains(low, n) {
			return true
		}
	}
	return false
}

func Plan(input string) []PlanStep {
	clean := strings.TrimSpace(input)
	if clean == "" {
		return nil
	}
	// Negation: "don't open notepad" must never plan opening notepad.
	if isNegated(strings.ToLower(clean)) {
		return nil
	}
	// v6.4: close verb -> close step; question form -> no action plan.
	if st, ok := CloseCommandStep(clean); ok {
		return []PlanStep{st}
	}
	if steps, refusal, ok := SearchCommand(clean); ok {
		if refusal != "" {
			return []PlanStep{{Action: "reply", Text: refusal, Status: "pending"}}
		}
		return steps
	}
	if st, ok := BrowserCommandStep(clean); ok {
		return []PlanStep{st}
	}
	if steps, ok := ActionSteps(clean); ok {
		return steps
	}
	// v7.17: any calculation triggers (open+type when calculator
	// named, verified reply otherwise), even in question form.
	if steps, _, ok := CalculationSteps(clean); ok {
		return steps
	}
	if IsQuestionForm(clean) && !readOnlyQuestion(clean) {
		if st, ok := PoliteRequestStep(clean); ok {
			return []PlanStep{st}
		}
		return nil
	}
	// Verb-first politeness prefixes.
	for _, pf := range []string{"please ", "pls ", "দয়া করে ", "একটু "} {
		if strings.HasPrefix(strings.ToLower(clean), pf) {
			clean = strings.TrimSpace(clean[len(pf):])
			break
		}
	}
	// Check if single shell command first so we don't split on "and" inside a command
	if step, ok := matchShell(clean); ok {
		return []PlanStep{step}
	}

	splitter := regexp.MustCompile(`(?i)\s+(?:and then|then|এবং|তারপর)\s+|\s+and\s+`)
	parts := splitter.Split(clean, -1)
	var steps []PlanStep
	for _, part := range parts {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		if isNegated(strings.ToLower(p)) {
			continue
		}
		if s, ok := matchSingleStep(p); ok {
			steps = append(steps, s)
		}
	}
	return steps
}

func matchShell(raw string) (PlanStep, bool) {
	low := strings.ToLower(strings.TrimSpace(raw))
	prefixes := []string{"run command ", "run shell ", "powershell ", "exec ", "কমান্ড চালাও "}
	for _, pf := range prefixes {
		if strings.HasPrefix(low, pf) {
			cmd := strings.TrimSpace(raw[len(pf):])
			if cmd != "" {
				return PlanStep{
					Action:           "shell",
					Target:           cmd,
					Label:            "Run command: " + security.Redact(cmd),
					LabelBN:          "কমান্ড চালান: " + security.Redact(cmd),
					RequiresApproval: true,
					Status:           "pending",
				}, true
			}
		}
	}
	return PlanStep{}, false
}

var appNames = map[string]string{
	"notepad": "notepad", "নোটপ্যাড": "notepad",
	"calculator": "calculator", "calc": "calculator", "ক্যালকুলেটর": "calculator",
	"chrome": "chrome", "ক্রোম": "chrome",
	"edge": "edge", "এজ": "edge",
	"browser": "browser", "ব্রাউজার": "browser",
	"explorer": "explorer", "files": "explorer", "file explorer": "explorer", "ফাইল": "explorer", "ফাইল ম্যানেজার": "explorer",
	"settings": "settings", "সেটিংস": "settings", "windows settings": "settings",
	"windows setting": "settings", "setting": "settings",
	"terminal": "terminal", "টার্মিনাল": "terminal",
	"cmd": "cmd", "command prompt": "cmd",
	"powershell": "powershell",
	"paint":      "paint", "পেইন্ট": "paint",
	"task manager": "task manager", "taskmgr": "task manager", "টাস্ক ম্যানেজার": "task manager",
	"vscode": "vscode", "vs code": "vscode", "ভিএস কোড": "vscode",
	"youtube": "youtube", "ইউটিউব": "youtube",
	"gmail": "gmail", "জিমেইল": "gmail",
	"spotify": "spotify", "স্পটিফাই": "spotify",
	"camera": "camera", "ক্যামেরা": "camera",
	"word": "word", "excel": "excel",
	"capcut": "capcut", "ক্যাপকাট": "capcut", "telegram": "telegram",
	"whatsapp": "whatsapp", "discord": "discord", "zoom": "zoom",
	"vlc": "vlc", "firefox": "firefox", "brave": "brave",
	"powerpoint": "powerpoint", "photoshop": "photoshop",
	"downloads": "downloads", "documents": "documents",
	"canva": "canva", "figma": "figma", "obs": "obs", "premiere": "premiere",
	"illustrator": "illustrator", "notion": "notion", "slack": "slack",
	"opera": "opera", "teams": "teams", "sticky notes": "sticky notes",
	"media player": "media player", "winrar": "winrar",
	"control panel": "control panel", "recycle bin": "recycle bin",
}

func matchSingleStep(raw string) (PlanStep, bool) {
	low := strings.ToLower(strings.TrimSpace(raw))
	low = strings.TrimRight(low, "।.!?,")

	// Screenshot
	if containsAny(low, "screenshot", "screen shot", "capture screen", "স্ক্রিনশট", "স্ক্রিন শট") {
		return PlanStep{Action: "screenshot", Label: "Take screenshot", LabelBN: "স্ক্রিনশট নেওয়া", Status: "pending"}, true
	}

	// Live screen view
	if containsAny(low, "show screen", "live screen", "see my screen", "watch screen", "view screen", "স্ক্রিন দেখাও", "লাইভ স্ক্রিন") {
		return PlanStep{Action: "view_screen", Label: "Show live screen feed", LabelBN: "লাইভ স্ক্রিন ফিড দেখানো", Status: "pending"}, true
	}

	// Muse connect
	if containsAny(low, "connect muse", "muse connect", "open muse", "মিউজ কানেক্ট", "মিউজ") {
		return PlanStep{Action: "muse", Label: "Open Muse one-click connect", LabelBN: "Muse ওয়ান-ক্লিক কানেক্ট", Status: "pending"}, true
	}

	// System stats (battery, ram, memory, status)
	if containsAny(low, "battery", "ram usage", "memory usage", "system status", "system info", "laptop status", "check battery", "ব্যাটারি", "র‍্যাম", "মেমোরি", "সিস্টেম স্ট্যাটাস") {
		return PlanStep{Action: "stats", Label: "Check laptop health", LabelBN: "ল্যাপটপের অবস্থা পরীক্ষা", Status: "pending"}, true
	}

	// Open app FIRST: "open windows settings" must launch Settings
	// (ms-settings:), not list open windows (photo bug). Only a bare
	// "open windows" with nothing after it means list.
	if strings.HasPrefix(low, "open ") || strings.HasPrefix(low, "launch ") || strings.HasPrefix(low, "start ") {
		idx := strings.IndexByte(raw, ' ')
		target := strings.TrimRight(strings.TrimSpace(raw[idx+1:]), "।.!?,")
		target = CleanOpenTarget(target)
		lt := strings.ToLower(target)
		if lt != "" && lt != "windows" && lt != "window" {
			return PlanStep{Action: "open", Target: target, Label: "Open " + target, LabelBN: target + " খোলা", Status: "pending"}, true
		}
	}
	// Open windows list
	if containsAny(low, "list windows", "open windows", "active windows", "what is open", "খোলা উইন্ডো", "উইন্ডো দেখাও") {
		return PlanStep{Action: "windows", Label: "List open windows", LabelBN: "খোলা উইন্ডো তালিকা", Status: "pending"}, true
	}

	// Media / volume
	if containsAny(low, "volume up", "louder", "increase volume", "vol up", "volume barao", "ভলিউম বাড়াও", "সাউন্ড বাড়াও") {
		return PlanStep{Action: "media", Target: "vol_up", Label: "Increase volume", LabelBN: "ভলিউম বাড়ানো", Status: "pending"}, true
	}
	if containsAny(low, "volume down", "quieter", "decrease volume", "vol down", "volume komao", "ভলিউম কমাও", "সাউন্ড কমাও") {
		return PlanStep{Action: "media", Target: "vol_down", Label: "Decrease volume", LabelBN: "ভলিউম কমানো", Status: "pending"}, true
	}
	if containsAny(low, "mute", "unmute", "মিউট", "সাউন্ড বন্ধ") {
		return PlanStep{Action: "media", Target: "mute", Label: "Toggle mute", LabelBN: "মিউট টগল", Status: "pending"}, true
	}
	if containsAny(low, "play music", "pause music", "play/pause", "play pause", "গান চালাও", "গান থামাও") {
		return PlanStep{Action: "media", Target: "play_pause", Label: "Toggle media play/pause", LabelBN: "মিডিয়া প্লে/পজ", Status: "pending"}, true
	}

	// Lock PC (Safe Mode requires approval!)
	if containsAny(low, "lock laptop", "lock pc", "lock screen", "lock computer", "ল্যাপটপ লক", "স্ক্রিন লক") {
		return PlanStep{Action: "lock", Label: "Lock laptop screen", LabelBN: "ল্যাপটপ লক করা", RequiresApproval: true, Status: "pending"}, true
	}

	// Scroll
	if containsAny(low, "scroll down", "নিচে স্ক্রল") {
		return PlanStep{Action: "scroll", Target: "down", Label: "Scroll down", LabelBN: "নিচে স্ক্রল", Status: "pending"}, true
	}
	if containsAny(low, "scroll up", "উপরে স্ক্রল") {
		return PlanStep{Action: "scroll", Target: "up", Label: "Scroll up", LabelBN: "উপরে স্ক্রল", Status: "pending"}, true
	}

	// Hotkeys
	if containsAny(low, "minimize all", "show desktop", "সব মিনিমাইজ", "ডেস্কটপ দেখাও") {
		return PlanStep{Action: "hotkey", Target: "win+d", Label: "Show desktop (Win+D)", LabelBN: "ডেস্কটপ দেখান (Win+D)", Status: "pending"}, true
	}
	if containsAny(low, "switch window", "alt tab", "উইন্ডো বদলাও") {
		return PlanStep{Action: "hotkey", Target: "alt+tab", Label: "Switch window (Alt+Tab)", LabelBN: "উইন্ডো পরিবর্তন", Status: "pending"}, true
	}
	if containsAny(low, "copy that", "press ctrl+c", "কপি করো") {
		return PlanStep{Action: "hotkey", Target: "ctrl+c", Label: "Copy (Ctrl+C)", LabelBN: "কপি (Ctrl+C)", Status: "pending"}, true
	}
	if containsAny(low, "paste", "press ctrl+v", "পেস্ট করো") {
		return PlanStep{Action: "hotkey", Target: "ctrl+v", Label: "Paste (Ctrl+V)", LabelBN: "পেস্ট (Ctrl+V)", Status: "pending"}, true
	}
	if containsAny(low, "undo", "আন্ডু") {
		return PlanStep{Action: "hotkey", Target: "ctrl+z", Label: "Undo (Ctrl+Z)", LabelBN: "আন্ডু (Ctrl+Z)", Status: "pending"}, true
	}
	if containsAny(low, "save file", "press ctrl+s", "সেভ করো") {
		return PlanStep{Action: "hotkey", Target: "ctrl+s", Label: "Save (Ctrl+S)", LabelBN: "সেভ (Ctrl+S)", Status: "pending"}, true
	}
	if strings.HasPrefix(low, "press ") {
		combo := strings.TrimSpace(low[len("press "):])
		if combo != "" {
			return PlanStep{Action: "hotkey", Target: combo, Label: "Press " + strings.ToUpper(combo), LabelBN: combo + " চাপুন", Status: "pending"}, true
		}
	}

	// Search YouTube
	if q, ok := extractQuery(raw, []string{"search youtube for ", "youtube search ", "youtube e search koro ", "ইউটিউবে সার্চ করো ", "ইউটিউবে খোঁজো "}); ok {
		u := "https://www.youtube.com/results?search_query=" + url.QueryEscape(q)
		return PlanStep{Action: "open", Target: u, Label: "Search YouTube: " + q, LabelBN: "ইউটিউবে সার্চ: " + q, Status: "pending"}, true
	}

	// Search Google
	if q, ok := extractQuery(raw, []string{"search google for ", "search for ", "google ", "google e search koro ", "গুগলে সার্চ করো ", "সার্চ করো "}); ok {
		u := "https://www.google.com/search?q=" + url.QueryEscape(q)
		return PlanStep{Action: "open", Target: u, Label: "Search web: " + q, LabelBN: "ওয়েবে সার্চ: " + q, Status: "pending"}, true
	}

	// Type / write text (supports English and Bangla!)
	if txt, ok := extractQuery(raw, []string{"type ", "write ", "লিখো ", "টাইপ করো "}); ok {
		txt = strings.Trim(txt, "\"'")
		return PlanStep{Action: "type", Text: txt, Label: "Type: " + security.Redact(txt), LabelBN: "টাইপ: " + security.Redact(txt), Status: "pending"}, true
	}

	// Open URL
	if strings.HasPrefix(low, "open http://") || strings.HasPrefix(low, "open https://") {
		target := strings.TrimSpace(raw[5:])
		return PlanStep{Action: "open", Target: target, Label: "Open " + target, LabelBN: "খোলুন: " + target, Status: "pending"}, true
	}

	// Open app (EN + Banglish + Bangla suffix "খোলো" / "open")
	if strings.HasPrefix(low, "open ") || strings.HasPrefix(low, "launch ") || strings.HasPrefix(low, "start ") {
		idx := strings.IndexByte(raw, ' ')
		target := strings.TrimSpace(raw[idx+1:])
		target = CleanOpenTarget(strings.TrimRight(target, "।.!?,"))
		_ = target
		if target != "" {
			return PlanStep{Action: "open", Target: target, Label: "Open " + target, LabelBN: target + " খোলা", Status: "pending"}, true
		}
	}
	if strings.HasSuffix(low, " kholo") || strings.HasSuffix(low, " খোলো") || strings.HasSuffix(low, " খুলুন") || strings.HasSuffix(low, " ওপেন করো") {
		if mapped := TokenMatchApp(low); mapped != "" {
			return PlanStep{Action: "open", Target: mapped, Label: "Open " + mapped, LabelBN: mapped + " খোলা", Status: "pending"}, true
		}
		fields := strings.Fields(raw)
		if len(fields) >= 2 {
			target := strings.TrimSpace(strings.Join(fields[:len(fields)-1], " "))
			return PlanStep{Action: "open", Target: target, Label: "Open " + target, LabelBN: target + " খোলা", Status: "pending"}, true
		}
	}

	return PlanStep{}, false
}

func extractQuery(raw string, prefixes []string) (string, bool) {
	low := strings.ToLower(strings.TrimSpace(raw))
	trimmed := strings.TrimSpace(raw)
	for _, pf := range prefixes {
		if strings.HasPrefix(low, pf) {
			q := strings.TrimSpace(trimmed[len(pf):])
			q = strings.TrimRight(q, "।.!?,")
			if q != "" {
				return q, true
			}
		}
	}
	return "", false
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func answerBuiltinKnowledge(input, lang string) (string, bool) {
	low := strings.ToLower(strings.TrimSpace(input))

	// Greetings
	if containsAny(low, "hello", "hi", "hey", "good morning", "good evening", "assalamu", "salam", "হ্যালো", "হাই", "নমস্কার", "সালাম") && len([]rune(low)) < 36 {
		if lang == "bn" {
			return "হ্যালো! আমি অরবিটাল এজেন্ট — কোনো API কী ছাড়াই আপনার ল্যাপটপ নিয়ন্ত্রণ করতে প্রস্তুত। আজ আপনাকে কীভাবে সাহায্য করব?", true
		}
		return "Hello! I'm Orbital Agent — ready to see your screen and control your laptop locally, with no API key needed. What would you like to do?", true
	}

	// How are you
	if containsAny(low, "how are you", "kemon acho", "কেমন আছো", "কেমন আছেন") {
		if lang == "bn" {
			return "আমি একদম ভালো আছি এবং আপনার ল্যাপটপের সাথে সংযুক্ত আছি! কোনো কাজ বলুন।", true
		}
		return "I'm running smoothly and locked in locally. Tell me what you want on your laptop!", true
	}

	// Identity / Capabilities
	if containsAny(low, "who are you", "what can you do", "help", "তুমি কে", "তুমি কী করতে পারো", "সাহায্য") {
		if lang == "bn" {
			return "আমি অরবিটাল এজেন্ট। আমি আপনার লাইভ স্ক্রিন দেখতে পারি, বাংলা ও ইংরেজিতে কথা বলতে পারি, অ্যাপ খুলতে পারি, বাংলা/ইংরেজি টাইপ করতে পারি, ভলিউম ও উইন্ডো নিয়ন্ত্রণ করতে পারি, স্ক্রিনশট নিতে পারি এবং এক ক্লিকে Muse কানেক্ট করতে পারি — কোনো API কী ছাড়াই।", true
		}
		return "I'm Orbital Agent, your single-exe local desktop assistant. I can stream your live screen, speak & listen in English/Bangla, open apps, type Unicode text, control mouse/keys/volume/windows, take screenshots, connect to Muse in one click, and run approved commands — zero API keys required.", true
	}

	// Time & Date
	now := time.Now()
	if containsAny(low, "what time", "current time", "time now", "shomoy koto", "সময় কত", "কয়টা বাজে") {
		if lang == "bn" {
			return fmt.Sprintf("এখন সময় %s।", now.Format("3:04 PM")), true
		}
		return fmt.Sprintf("It is %s right now.", now.Format("3:04 PM")), true
	}
	if containsAny(low, "what date", "today's date", "date today", "what day", "আজকের তারিখ", "তারিখ কত", "আজ কী বার") {
		if lang == "bn" {
			return fmt.Sprintf("আজ %s।", now.Format("Monday, January 2, 2006")), true
		}
		return fmt.Sprintf("Today is %s.", now.Format("Monday, January 2, 2006")), true
	}

	// Thanks
	if containsAny(low, "thank you", "thanks", "ধন্যবাদ") && len([]rune(low)) < 32 {
		if lang == "bn" {
			return "আপনাকে স্বাগতম! আর কিছু লাগলে বলুন।", true
		}
		return "You're welcome! Let me know what's next.", true
	}

	// Simple offline arithmetic calculator (e.g. "calculate 25 * 4" or "12 + 30")
	if res, ok := tryMath(low); ok {
		if lang == "bn" {
			return fmt.Sprintf("ফলাফল হলো %s।", res), true
		}
		return fmt.Sprintf("The answer is %s.", res), true
	}

	return "", false
}

var mathRe = regexp.MustCompile(`(-?\d+(?:\.\d+)?)\s*([+\-*/x×÷])\s*(-?\d+(?:\.\d+)?)`)

func tryMath(s string) (string, bool) {
	if r, ok := EvaluateCalculation(s); ok {
		parts := strings.Split(r, " = ")
		return parts[len(parts)-1], true
	}
	return "", false
}

func stepTargetText(s PlanStep) string {
	// click_at target is coordinates; the label names the control
	// ("Click Send"), so tier classification must see the label —
	// mirrors the Muse bridge label check (coverage P0-3).
	if s.Action == "click_at" || s.Action == "click" {
		return s.Label + " " + s.Target
	}
	if s.Text != "" {
		return s.Text
	}
	return s.Target
}

// AllStepsDone: every step finished done (no failed/cancelled/
// needs_confirm/guide). Model "Done!" text may only be prepended
// when this is true (coverage false-done fix).
func AllStepsDone(resp Response) bool {
	if resp.PendingConfirm != nil || len(resp.Steps) == 0 {
		return false
	}
	for _, s := range resp.Steps {
		if s.Status != "done" {
			return false
		}
		// Dispatched-but-unverified is not verified done.
		if s.Outcome == system.OutcomeUnknown || s.Outcome == system.OutcomeFailed {
			return false
		}
	}
	return true
}

// PartialNote: honest prefix when a plan partly failed, is pending
// approval, or had steps dropped before execution.
func PartialNote(resp Response, lang string, dropped int) string {
	done := 0
	for _, s := range resp.Steps {
		if s.Status == "done" {
			done++
		}
	}
	if lang == "bn" {
		note := fmt.Sprintf("আংশিক হয়েছে: %d/%d ধাপ সম্পন্ন।", done, len(resp.Steps))
		if dropped > 0 {
			note += fmt.Sprintf(" %dটি ধাপ করা যায়নি।", dropped)
		}
		if resp.PendingConfirm != nil {
			note += " অনুমোদনের অপেক্ষায় আছে।"
		}
		return note
	}
	note := fmt.Sprintf("Partially done: %d of %d steps completed.", done, len(resp.Steps))
	if dropped > 0 {
		note += fmt.Sprintf(" %d step(s) could not be run.", dropped)
	}
	if resp.PendingConfirm != nil {
		note += " Waiting for your approval."
	}
	return note
}

func StepTier(s PlanStep) int {
	tier, _ := security.Classify(s.Action, stepTargetText(s))
	return tier
}

// ExecuteStep runs one approved step. guideMode is re-checked at
// execution time: if the user switched to Guide after the approval
// was created, the step is refused (audit #7). Prefer
// ExecuteStepChecked, which also re-checks read-only mode.
func (e *Engine) ExecuteStep(step PlanStep, lang string, guideMode bool) system.ActionResult {
	return e.ExecuteStepChecked(step, lang, ProcessOptions{GuideMode: guideMode})
}

// ExecuteStepChecked is the post-approval dispatch gate: stop,
// guide and read-only are all re-checked at execution time (a mode
// switch after approval creation must not execute), the step is
// re-validated, and click Target Locks are re-resolved in runStep.
// Approval itself is the caller's job — this never re-asks, so an
// approved Ask-every-time step executes exactly once.
func (e *Engine) ExecuteStepChecked(step PlanStep, lang string, opts ProcessOptions) system.ActionResult {
	gate := DispatchGateFor(opts, e.isStopped() || system.IsStopped())
	// Ask/Dual/tier were settled by the approval that led here;
	// only the blocking modes are re-checked at dispatch.
	gate.Policy = security.ApprovalPolicy{}
	decision, reason := gate.Check(step.Action, blindTargetText(step), StepTier(step), false)
	if decision == security.DecisionBlocked {
		msg, msgBN := "Action not executed: "+reason+".", "কাজ করা হয়নি: "+reason+"।"
		if opts.ReadOnlyMode && !ReadOnlyStep(step) {
			msg = "Read-only mode is on: action not executed. Switch to Do mode first."
			msgBN = "রিড-অনলি মোড চালু: কাজ করা হয়নি। আগে Do মোড চালু করুন।"
		} else if opts.GuideMode && !ReadOnlyStep(step) {
			msg = "Guide mode is on: showing only, action not executed. Switch to Do mode first."
			msgBN = "গাইড মোড চালু: শুধু দেখাচ্ছি, কাজ করা হয়নি। আগে Do মোড চালু করুন।"
		} else if e.isStopped() || system.IsStopped() {
			msg, msgBN = "Stopped by user: action not executed.", "থামানো আছে: কাজ করা হয়নি।"
		}
		return system.ActionResult{OK: false, Action: step.Action,
			Outcome: system.OutcomeFailed, Message: msg, MessageBN: msgBN}
	}
	if err := ValidateStep(step); err != nil {
		return system.ActionResult{OK: false, Action: step.Action,
			Outcome: system.OutcomeFailed,
			Message: "Invalid step, not executed: " + err.Error(), MessageBN: "ভুল ধাপ, কাজ করা হয়নি।"}
	}
	system.ClearAgentCursor() // approved/explicit step: execute it
	res, _ := runStep(&step, lang)
	return res
}

// CleanOpenTarget strips articles/politeness/app-suffix and token-matches
// known apps ("please open the CapCut app" -> "capcut").
func CleanOpenTarget(t string) string {
	t = strings.TrimSpace(strings.TrimRight(t, "।.!?,"))
	low := strings.ToLower(t)
	for _, pf := range []string{"please ", "pls ", "the ", "a ", "an ", "my ", "একটু ", "দয়া করে "} {
		if strings.HasPrefix(low, pf) {
			t = strings.TrimSpace(t[len(pf):])
			low = strings.ToLower(t)
		}
	}
	for _, sf := range []string{" app", " application", " অ্যাপ", "টা", "টি"} {
		if strings.HasSuffix(low, sf) {
			t = strings.TrimSpace(t[:len(t)-len(sf)])
			low = strings.ToLower(t)
		}
	}
	if mapped, ok := appNames[low]; ok {
		return mapped
	}
	if mapped := TokenMatchApp(low); mapped != "" && len(strings.Fields(low)) <= 4 {
		return mapped
	}
	return t
}

// TokenMatchApp: longest known app name appearing as whole tokens
// (substring false positives like "word" in "password" rejected).
func TokenMatchApp(low string) string {
	best, bestLen := "", 0
	for k, mapped := range appNames {
		if containsPhraseTokens(low, k) &&
			(len(k) > bestLen || len(k) == bestLen && mapped < best) {
			best, bestLen = mapped, len(k)
		}
	}
	return best
}

var executableActions = map[string]bool{
	"open": true, "type": true, "hotkey": true, "click": true, "scroll": true,
	"media": true, "screenshot": true, "stats": true, "windows": true,
	"lock": true, "shell": true, "muse": true, "view_screen": true,
	"close_app": true, "window": true, "clipboard": true, "click_at": true, "wait": true,
}

// ValidateStep: plan steps must be executable before approval/execution.
func ValidateStep(st PlanStep) error {
	if !executableActions[st.Action] {
		return fmt.Errorf("non-executable step %q", st.Action)
	}
	switch st.Action {
	case "open", "shell", "close_app":
		if strings.TrimSpace(st.Target) == "" {
			return fmt.Errorf("%s step has no target", st.Action)
		}
	case "type":
		if strings.TrimSpace(st.Text) == "" {
			return fmt.Errorf("type step has no text")
		}
	case "hotkey":
		if _, _, err := security.ParseHotkey(st.Target); err != nil {
			return err
		}
	case "click_at", "click":
		parts := strings.Split(strings.TrimSpace(st.Target), ",")
		if len(parts) != 2 {
			return fmt.Errorf("%s step target is not x,y fractions", st.Action)
		}
		fx, err1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		fy, err2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
		if err1 != nil || err2 != nil || math.IsNaN(fx) || math.IsNaN(fy) ||
			fx < 0 || fx > 1 || fy < 0 || fy > 1 {
			return fmt.Errorf("%s step target is not x,y fractions", st.Action)
		}
	case "window":
		if strings.TrimSpace(st.Target) == "" {
			return fmt.Errorf("window step has no target")
		}
	case "clipboard":
		if strings.TrimSpace(st.Text) == "" && strings.TrimSpace(st.Target) == "" {
			return fmt.Errorf("clipboard step has no text")
		}
	}
	switch strings.ToLower(strings.TrimSpace(st.Button)) {
	case "", "left", "right", "middle":
	default:
		return fmt.Errorf("invalid click button %q", st.Button)
	}
	return nil
}

func ReadOnlyStep(st PlanStep) bool {
	switch st.Action {
	case "stats", "windows", "view_screen":
		return true
	}
	return false
}

// GuideTextBN: per-step Bangla guide overlay text.
func GuideTextBN(st PlanStep) string {
	label := st.LabelBN
	if label == "" {
		label = st.Label
	}
	return "গাইড: " + label + " — এখানে নিজে করুন, আমি শুধু দেখাচ্ছি। করতে চাইলে করুন মোড চালু করুন।"
}

// GuideTextEN: per-step English guide overlay text (v5.4 language rule).
func GuideTextEN(st PlanStep) string {
	label := st.Label
	if label == "" {
		label = st.LabelBN
	}
	return "Guide: " + label + " — do it here yourself, I am only showing you. Switch to Do mode and I will do it."
}

// pickBilingual: some brain replies are stored "Bangla / English";
// show only the reply language (v5.4 single-language rule).
func pickBilingual(text, lang string) string {
	parts := strings.Split(text, " / ")
	if len(parts) != 2 {
		return text
	}
	bnPart, enPart := parts[0], parts[1]
	if ContainsBangla(enPart) && !ContainsBangla(bnPart) {
		bnPart, enPart = enPart, bnPart
	}
	if lang == "bn" {
		return bnPart
	}
	return enPart
}

// DualCheckStep is the second verifier (Arena P0 blind
// independent check): it sees the action and the actual target
// only — never the planner's label — and independently
// re-classifies. Disagreement routes to approval, never executes
// silently. Tier 2 risky targets and planner-flagged Tier 1 steps
// are disagreements (previously both passed). A click without a
// Target Lock fingerprint is unidentified and disagrees: coords
// plus a label are not identity.
func DualCheckStep(st PlanStep, tier int) string {
	if err := ValidateStep(st); err != nil {
		return "invalid step"
	}
	if (st.Action == "click" || st.Action == "click_at") && st.Fingerprint == "" {
		return "click target not independently identified (no target lock)"
	}
	target := blindTargetText(st)
	if reason := security.DualCheckReason(st.Action, target, tier, st.RequiresApproval); reason != "" {
		return reason
	}
	if st.Action == "click_at" || st.Action == "click" {
		var x, y float64
		if _, err := fmt.Sscanf(st.Target, "%g,%g", &x, &y); err != nil || x < 0 || x > 1 || y < 0 || y > 1 {
			return "click coordinates out of range"
		}
		// Locked element identity is observed context, not the
		// planner label: a risky locked control below Tier 3
		// disagrees.
		if st.LockName != "" && tier < 3 && security.RiskyText(st.LockName) {
			return "locked control is risky but below tier 3"
		}
	}
	return ""
}
