package main

// Brain v6 route: when the Orbital brain is selected and a GGUF
// brain (v6+) is installed via Brain Update, it answers/plans.
// Chat-vs-command gate, in order:
//  1. deterministic rules (negation / question-form never execute)
//  2. Brain v6 mode (chat|command|mixed|confirm) + confidence
//  3. Brain v5 intent gate (threshold/margin) as wrong-trigger check
//  4. step allowlist + ValidateStep; executor tiers unchanged
//     (Tier-3 shell/admin/delete/send/install still ask Allow,
//     Safe Mode floor unchanged; no raw shell from model output)
// Chat never invokes the executor. A command never sits idle: if
// the model gives no usable plan for an explicit instruction, the
// deterministic v5 hands plan it. Conversation history is passed
// so "ha, koro" confirms the discussed task; a bare confirmation
// with no discussed task asks instead of guessing.

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"time"

	"orbital-agent/internal/brain"
	"orbital-agent/internal/config"
	"orbital-agent/internal/llm"
)

// Exact system prompt Brain v6 was trained with (dataset system
// message). Changing it degrades the trained behavior.
const brainV6SystemPrompt = "You are Orbital Brain, the built-in brain of Orbital Agent on the user's computer. Understand English, Bangla script and roman Bangla, including vague, incomplete or misspelled instructions. For an action request reply ONLY with compact JSON: {\"intent\":...,\"confidence\":0..1,\"steps\":[{\"action\":...,\"target\":...,\"value\":...}],\"reply\":\"short spoken reply\"}. Actions: open_app, open_url, search_web, click, type, key, hotkey, scroll, wait, verify, ask_user, answer, close_app, switch_window, set_volume, screenshot, note. Never execute on negation or question-form. Ask first for payment, personal info, credentials, delete, send/publish, install, shutdown. For normal questions/chat reply normally in the user's language, no JSON. First decide mode: chat (reply only, NO action), command (execute), mixed (reply + execute), confirm (execute discussed task). Include \"mode\" in JSON plans."

type brainV6Plan struct {
	Mode       string  `json:"mode"`
	Intent     string  `json:"intent"`
	Confidence float64 `json:"confidence"`
	Steps      []struct {
		Action string `json:"action"`
		Target string `json:"target"`
		Value  string `json:"value"`
	} `json:"steps"`
	Reply string `json:"reply"`
}

func parseBrainV6Plan(raw string) (brainV6Plan, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(strings.TrimSpace(s), "```")
	start, end := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if start < 0 || end <= start {
		return brainV6Plan{}, false
	}
	var p brainV6Plan
	if json.Unmarshal([]byte(s[start:end+1]), &p) != nil {
		return brainV6Plan{}, false
	}
	if p.Mode == "" && p.Intent == "" && len(p.Steps) == 0 {
		return brainV6Plan{}, false
	}
	return p, true
}

// mapBrainV6Steps converts trained actions to validated app steps.
// Non-executable trained actions (verify/answer/ask_user) and any
// shell-like output are dropped, never executed.
func mapBrainV6Steps(p brainV6Plan) []brain.PlanStep {
	var steps []brain.PlanStep
	for _, st := range p.Steps {
		if len(steps) >= 12 {
			break
		}
		action := strings.ToLower(strings.TrimSpace(st.Action))
		target := strings.TrimSpace(st.Target)
		value := strings.TrimSpace(st.Value)
		var step brain.PlanStep
		switch action {
		case "open_app", "open_url":
			step = brain.PlanStep{Action: "open", Target: target}
			if step.Target == "" {
				step.Target = value
			}
		case "search_web":
			q := target
			if q == "" {
				q = value
			}
			if q == "" {
				continue
			}
			step = brain.PlanStep{Action: "open",
				Target: "https://www.google.com/search?q=" + url.QueryEscape(q)}
		case "type":
			text := value
			if text == "" {
				text = target
			}
			step = brain.PlanStep{Action: "type", Text: text}
		case "key", "hotkey":
			k := target
			if k == "" {
				k = value
			}
			step = brain.PlanStep{Action: "hotkey", Target: strings.ToLower(k)}
		case "click":
			// Trained click targets are element names, not coords;
			// the vision loop grounds them. Without coordinates a
			// blind click is unsafe, so keep it as a named click
			// only when it looks like coordinates.
			if !strings.Contains(target, ",") {
				continue
			}
			step = brain.PlanStep{Action: "click_at", Target: target}
		case "scroll":
			step = brain.PlanStep{Action: "scroll", Target: target}
			if step.Target == "" {
				step.Target = value
			}
		case "wait":
			secs, _ := strconv.ParseFloat(firstNonEmpty(value, target), 64)
			if secs <= 0 {
				secs = 1
			}
			if secs > 30 {
				secs = 30
			}
			step = brain.PlanStep{Action: "wait",
				Target: strconv.Itoa(int(secs * 1000))}
		case "close_app":
			step = brain.PlanStep{Action: "close_app", Target: firstNonEmpty(target, value)}
		case "switch_window":
			step = brain.PlanStep{Action: "window", Target: firstNonEmpty(target, value)}
		case "set_volume":
			t := "vol_down"
			if strings.HasPrefix(value, "+") || strings.Contains(strings.ToLower(target), "up") {
				t = "vol_up"
			}
			if strings.Contains(strings.ToLower(target), "mute") {
				t = "mute"
			}
			step = brain.PlanStep{Action: "media", Target: t}
		case "next", "next_track":
			step = brain.PlanStep{Action: "media", Target: "next"}
		case "previous", "prev", "prev_track":
			step = brain.PlanStep{Action: "media", Target: "prev"}
		case "play_pause", "pause":
			step = brain.PlanStep{Action: "media", Target: "play_pause"}
		case "screenshot":
			step = brain.PlanStep{Action: "screenshot"}
		case "note":
			step = brain.PlanStep{Action: "clipboard", Text: firstNonEmpty(value, target)}
		default:
			continue // verify/answer/ask_user/shell/unknown: no execution
		}
		step.Status = "pending"
		step.Label = strings.TrimSpace(step.Action + " " + step.Target)
		step.LabelBN = step.Label
		if brain.ValidateStep(step) != nil {
			continue
		}
		steps = append(steps, step)
	}
	return steps
}

// deterministicFallback: v5 hands when the model plan maps to no
// executable steps (unknown/dropped actions). v7.22 gate fix:
// previously only explicit imperatives fell back, so "next gan dao"
// / "laptop slow hoye geche" replied claiming done with no action.
func deterministicFallback(text string, plan brainV6Plan) ([]brain.PlanStep, string) {
	if cs, result, ok := brain.CalculationSteps(text); ok {
		return cs, result + "."
	}
	if vs, ok := brain.ActionSteps(text); ok && len(vs) > 0 {
		return vs, ""
	}
	var steps []brain.PlanStep
	for _, st := range brain.Plan(text) {
		if st.Action != "shell" && brain.ValidateStep(st) == nil {
			steps = append(steps, st)
		}
	}
	if len(steps) > 0 {
		return steps, ""
	}
	// Safe intent mapping for known dropped-action intents.
	switch strings.ToLower(strings.TrimSpace(plan.Intent)) {
	case "next", "next_track":
		return []brain.PlanStep{{Action: "media", Target: "next", Status: "pending"}}, ""
	case "previous", "prev", "prev_track":
		return []brain.PlanStep{{Action: "media", Target: "prev", Status: "pending"}}, ""
	case "speed_up", "slow_pc", "laptop_slow":
		// Diagnose first: Task Manager shows what is eating CPU/RAM.
		return []brain.PlanStep{{Action: "open", Target: "task manager", Status: "pending"}}, ""
	}
	if strings.Contains(strings.ToLower(text), "slow") {
		return []brain.PlanStep{{Action: "open", Target: "task manager", Status: "pending"}}, ""
	}
	return nil, ""
}

// planAsksUser: model plan contains only ask_user (vague task) —
// surface the question instead of silently chatting.
func planAsksUser(plan brainV6Plan) bool {
	for _, st := range plan.Steps {
		if strings.EqualFold(strings.TrimSpace(st.Action), "ask_user") {
			return true
		}
	}
	return false
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

var bareConfirm = map[string]bool{
	"ha": true, "hya": true, "ha koro": true, "hya koro": true,
	"ok": true, "okay": true, "yes": true, "yes do it": true,
	"ok do it": true, "koro": true, "হ্যাঁ": true, "হ্যাঁ করো": true,
	"ঠিক আছে": true, "করো": true,
}

func isBareConfirm(text string) bool {
	return bareConfirm[strings.ToLower(strings.TrimSpace(
		strings.Trim(text, ".!। ")))]
}

// orbitalBrainV6Reply runs one turn on the installed GGUF brain.
// handled=false means no GGUF brain is active; caller uses v5.
func (a *app) orbitalBrainV6Reply(ctx context.Context, text string,
	cfg config.Config) (brain.Response, bool) {
	meta, path, ok := a.brains.ActiveGGUFBrain()
	if !ok {
		return brain.Response{}, false
	}
	lang := brain.DetectLanguage(text, cfg.Language)
	now := time.Now().Format(time.RFC3339)
	modelName := "Orbital Brain v" + meta.Version
	fail := func(msg string) brain.Response {
		a.eng.RememberTurn(text, msg)
		return brain.Response{Reply: msg, SpeakText: msg, Language: lang,
			Engine: "orbital-brain", Provider: "Orbital Brain",
			Model: modelName, Timestamp: now}
	}
	// Conversation context (last turns) for confirm/mixed handling.
	var history []llm.ChatMessage
	for _, h := range a.eng.History() {
		role := "user"
		if h.Role == "assistant" || h.Role == "orbital" {
			role = "assistant"
		}
		history = append(history, llm.ChatMessage{Role: role, Content: h.Text})
	}
	if len(history) > 8 {
		history = history[len(history)-8:]
	}
	raw, err := a.llmManager().ChatBrainFile(ctx, path,
		brainV6SystemPrompt, history, text)
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			if lang == "bn" {
				return fail("থামানো হয়েছে।"), true
			}
			return fail("Stopped."), true
		}
		// Honest failure, no silent v5 fallback (selection truth).
		if lang == "bn" {
			return fail("Orbital Brain v" + meta.Version + " উত্তর দেয়নি। Brain Update আবার চালান, অথবা আগের ব্রেনে ফিরে যান।"), true
		}
		return fail("Orbital Brain v" + meta.Version + " did not answer. Run Brain Update again, or roll back to the previous brain."), true
	}
	plan, isJSON := parseBrainV6Plan(raw)
	reply := strings.TrimSpace(raw)
	if isJSON && strings.TrimSpace(plan.Reply) != "" {
		reply = strings.TrimSpace(plan.Reply)
	}

	// Gate 1: deterministic — negation/question never execute.
	negated := brain.NegatedActionCommand(text)
	question := brain.IsQuestionForm(text) && !brain.IsExplicitImperative(text)
	explicit := brain.IsExplicitImperative(text) && !negated

	// Gate 2: mode. Plain text (no JSON) is chat by training.
	mode := strings.ToLower(strings.TrimSpace(plan.Mode))
	if !isJSON {
		mode = "chat"
	}
	wantExec := isJSON && (mode == "command" || mode == "mixed" ||
		mode == "confirm" || (mode == "" && len(plan.Steps) > 0))

	// Bare confirmation with nothing discussed: ask, never guess.
	if isBareConfirm(text) && len(history) == 0 {
		if lang == "bn" {
			return fail("কোন কাজটা করব? একটু বলুন।"), true
		}
		return fail("Which task should I do? Please say it."), true
	}

	steps := mapBrainV6Steps(plan)

	// Gate 3: v5 wrong-trigger check. If v6 wants to execute but
	// v5 is confident this is chat/clarify territory and the user
	// gave no explicit imperative, ask instead of acting.
	// v7.22 gate fix: real v5 chat labels (ChattyV5Intent) and no
	// confidence bypass — v6 slips carried conf 0.96, so asking
	// only when v6 was unsure never fired.
	if wantExec && len(steps) > 0 && !explicit && !negated && !question {
		if intent, conf, margin, thr, marginMin, _, gateOK := brain.V5GateFrom(a.brains.ManagedBrainPath(), text); gateOK {
			if brain.ChattyV5Intent(intent) && conf >= thr && margin >= marginMin {
				if lang == "bn" {
					return fail("এটা কি কাজ হিসেবে করব, নাকি এমনি কথা বলছেন?"), true
				}
				return fail("Should I do that as a task, or are we just chatting?"), true
			}
		}
	}

	if negated || question || mode == "chat" || !wantExec {
		// Chat path: executor never invoked. But an explicit
		// instruction must not sit idle as chat (command->no-action
		// gate): fall through to deterministic hands below.
		if !(explicit && !negated && !question) {
			if reply == "" || isJSON {
				if lang == "bn" {
					reply = "ঠিক আছে।"
				} else {
					reply = "Okay."
				}
				if isJSON && strings.TrimSpace(plan.Reply) != "" {
					reply = strings.TrimSpace(plan.Reply)
				}
			}
			return fail(reply), true
		}
		steps = nil // model said chat; deterministic hands decide
	}

	if len(steps) == 0 && (explicit || wantExec) {
		// Command with no usable model plan: v5 deterministic hands.
		if fs, fr := deterministicFallback(text, plan); len(fs) > 0 {
			steps = fs
			if fr != "" {
				reply = fr
			}
		}
	}
	if len(steps) == 0 {
		if wantExec && planAsksUser(plan) {
			if lang == "bn" {
				return fail("কোন কাজটা করব? একটু নির্দিষ্ট করে বলুন।"), true
			}
			return fail("Which task should I do? Please say it specifically."), true
		}
		if explicit || wantExec {
			// Honest failure — never claim done with no action.
			if lang == "bn" {
				return fail("কাজটা trigger করতে পারিনি। আরেকটু নির্দিষ্ট করে বলুন — যেমন অ্যাপের নাম আর ঠিক কী করতে হবে।"), true
			}
			return fail("I could not trigger that action. Please say it more specifically — for example the app name and exactly what to do."), true
		}
		if reply == "" {
			reply = "…"
		}
		return fail(reply), true
	}
	// Hard floor on user text: payment/personal/credential/form
	// keywords ask before any execution, Safe Mode on or off.
	if brain.HardFloorUserText(text) {
		if lang == "bn" {
			return fail("এটা personal/payment সংক্রান্ত কাজ — আপনার অনুমতি ছাড়া করব না। নিশ্চিত করলে আবার বলুন।"), true
		}
		return fail("That involves personal/payment information — I will not do it without your confirmation. Please confirm explicitly."), true
	}
	if ctx != nil && ctx.Err() != nil {
		if lang == "bn" {
			return fail("থামানো হয়েছে।"), true
		}
		return fail("Stopped."), true
	}
	cfg = a.store.Get()
	opts := a.processOpts(cfg)
	opts.RemoteChat = nil
	opts.BrainPlan = nil
	opts.ExplicitUserCommand = false // model plan: tiers decide
	resp := a.eng.ContinuePlan(steps, lang, opts)
	a.eng.RememberTurn(text, reply)
	resp.Engine = "orbital-brain"
	resp.Provider = "Orbital Brain"
	resp.Model = modelName
	// False-done fix: prepend model text only if all steps done;
	// dropped executable actions (not verify/answer/ask) = partial.
	dropped := 0
	for _, s := range plan.Steps {
		switch strings.ToLower(strings.TrimSpace(s.Action)) {
		case "verify", "answer", "ask_user", "":
		default:
			dropped++
		}
	}
	if dropped > len(steps) {
		dropped -= len(steps)
	} else {
		dropped = 0
	}
	if brain.AllStepsDone(resp) && dropped == 0 {
		if reply != "" && !strings.Contains(resp.Reply, reply) {
			resp.Reply = reply + " " + resp.Reply
		}
	} else if len(resp.Steps) > 0 {
		resp.Reply = brain.PartialNote(resp, lang, dropped) + " " + resp.Reply
	}
	resp.SpeakText = resp.Reply
	return resp, true
}
