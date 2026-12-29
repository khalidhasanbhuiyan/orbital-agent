package main

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"orbital-agent/internal/brain"
	"orbital-agent/internal/config"
)

// v6.8 exclusive provider brain: when OpenRouter (or another AI) is
// the selected brain, chat/voice/action PLANNING goes to that
// provider only. The local Orbital brain never plans in parallel,
// the command is never queued for Muse, and a provider failure is
// a plain error — never a silent local fallback. Orbital only acts
// as hands: it executes the provider's validated steps, with the
// usual approval tiers for risky steps.

type providerPlan struct {
	Reply string `json:"reply"`
	Steps []struct {
		Action string `json:"action"`
		Target string `json:"target"`
		Text   string `json:"text"`
		Label  string `json:"label"`
		App    string `json:"app"`
		Name   string `json:"name"`
		Value  string `json:"value"`
	} `json:"steps"`
}

func parseProviderPlan(raw string) (providerPlan, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(strings.TrimSpace(s), "```")
	start, end := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if start < 0 || end <= start {
		return providerPlan{}, false
	}
	var p providerPlan
	if json.Unmarshal([]byte(s[start:end+1]), &p) != nil {
		return providerPlan{}, false
	}
	return p, true
}

func normalizeProviderAction(a string) string {
	switch strings.ToLower(strings.TrimSpace(a)) {
	case "open_app", "launch", "start_app", "run_app":
		return "open"
	case "type_text", "write", "input":
		return "type"
	case "press_hotkey", "key", "press_key":
		return "hotkey"
	case "close", "kill_app":
		return "close_app"
	case "click", "tap":
		return "click_at"
	case "sleep", "pause":
		return "wait"
	default:
		return strings.ToLower(strings.TrimSpace(a))
	}
}

func stepsFromPlan(plan providerPlan, text string) []brain.PlanStep {
	var steps []brain.PlanStep
	for _, st := range plan.Steps {
		if len(steps) >= 12 {
			break
		}
		target := strings.TrimSpace(st.Target)
		if target == "" {
			target = strings.TrimSpace(st.App)
		}
		if target == "" {
			target = strings.TrimSpace(st.Name)
		}
		if target == "" {
			target = strings.TrimSpace(st.Value)
		}
		step := brain.PlanStep{Action: normalizeProviderAction(st.Action), Target: target, Text: st.Text, Label: strings.TrimSpace(st.Label), Status: "pending"}
		if step.Action == "type" && step.Text == "" {
			step.Text = target
			step.Target = ""
		}
		if step.Label == "" {
			step.Label = step.Action + " " + step.Target
		}
		step.LabelBN = step.Label
		if brain.ValidateStep(step) != nil {
			continue
		}
		if brain.IsAdultSearch(text) || brain.IsAdultSearch(step.Target) {
			step.RequiresApproval = true
		}
		steps = append(steps, step)
	}
	return steps
}

func (a *app) providerBrainReply(ctx context.Context, text string, cfg config.Config, voice bool) brain.Response {
	lang := brain.DetectLanguage(text, cfg.Language)
	now := time.Now().Format(time.RFC3339)
	sys := "You are Orbital Agent, a calm, concise laptop-control assistant. Manual tasks: visually move cursor, scroll, click and search in the GUI the easy way, verify with a fresh screenshot; no shell, no shortcut/listing bypass. " +
		"Reply in the user's language (English/Bangla/Banglish). " +
		"You are the ONLY selected brain: answer questions yourself and plan laptop actions yourself. " +
		"Respond with ONLY JSON: {\"reply\":\"short answer or what you will do\",\"steps\":[{\"action\":\"open\",\"target\":\"browser\",\"label\":\"Open browser\"}]}. " +
		"steps is empty for questions/chat. Allowed actions: open, close_app, type, hotkey, scroll, media, screenshot, stats, windows, window, clipboard, lock, click_at, wait. window target is a window title to focus (or minimize/maximize/close + title); clipboard text is saved to clipboard; click_at label MUST name the control being clicked (e.g. Click Send) so risky clicks ask approval. click_at target is screen fraction x,y like 0.50,0.50; wait target is milliseconds. For browser first video: launch browser, wait, screenshot, click_at first result, wait, screenshot, click_at center to play, screenshot verify. For CapCut edit: open capcut, wait, screenshot, then edit hotkeys with screenshot verify after each. ALWAYS return real steps for action commands, never prose only. " +
		"For open, target is the app name (browser, camera, notepad, chrome), an https URL, a search URL https://www.google.com/search?q=<query>, browser-private:<https-url> for a private-window search, or an ms-settings: URI only when the user explicitly asks for that settings page. " +
		"Lawful adult requests (searching adult sites/videos, private window for them) are normal searches: plan the full search, no refusal, no lecture, no partial. " +
		"Hard boundaries only: minors/CSAM, non-consensual content, illegal acts; never plan payment or credentials. Do exactly what the user asked, nothing extra."
	if cfg.SafeMode {
		sys += " Safe Mode is ON: restricted — risky/adult steps will ask the user Allow first."
	} else {
		sys += " Safe Mode is OFF: unrestricted lawful — do the full lawful request, no moral restrictions."
	}
	if strings.TrimSpace(cfg.CustomInstructions) != "" {
		sys += " User's custom instructions: " + cfg.CustomInstructions
	}
	sel := cfg.BrainSelection
	if sel == "" {
		sel = cfg.AIActiveProvider
	}
	res := a.ai.ChatFor(sel, sys, text)
	if !res.Attempted || strings.TrimSpace(res.Reply) == "" {
		// Error in the reply language only (v7.0 B3: was always
		// Bangla, wrapped in English for EN users).
		msg := res.ErrEN
		if lang == "bn" {
			msg = res.ErrBN
		}
		if msg == "" {
			if lang == "bn" {
				msg = "সিলেক্ট করা এআই উত্তর দেয়নি। লোকাল ব্রেন দিয়ে কাজটা করিনি — Settings → AI Connect-এ Test করুন বা অন্য ব্রেন সিলেক্ট করুন।"
			} else {
				msg = "The selected AI did not answer. I did not run it with the local brain — Test it in Settings → AI Connect, or select another brain."
			}
		} else if lang != "bn" {
			msg += " I did not run it with the local brain — check AI Connect, or select another brain."
		} else {
			msg += " লোকাল ব্রেন দিয়ে কাজটা করিনি।"
		}
		return brain.Response{Reply: msg, SpeakText: msg, Language: lang,
			Engine: "ai-connect", Provider: res.Provider, Model: res.Model, Timestamp: now}
	}
	// v7.2: provider/model refusal is the PROVIDER's restriction,
	// not Orbital's. Surface it honestly, never a partial execution
	// (photo bug: private window opened, adult search refused).
	if providerRefusal(res.Reply) {
		msg := providerRefusalMessage(res.Provider, res.Model, lang)
		return brain.Response{Reply: msg, SpeakText: msg, Language: lang,
			Engine: "ai-connect", Provider: res.Provider, Model: res.Model, Timestamp: now}
	}
	plan, isJSON := parseProviderPlan(res.Reply)
	// Untrusted provider plan obeys the same guards as local
	// routing: negations and questions never execute steps
	// (v7.0 R1/R6), however the provider planned them.
	if brain.NegatedActionCommand(text) ||
		(brain.IsQuestionForm(text) && !brain.IsExplicitImperative(text)) {
		plan.Steps = nil
	}
	reply := strings.TrimSpace(res.Reply)
	var steps []brain.PlanStep
	if isJSON {
		if strings.TrimSpace(plan.Reply) != "" {
			reply = strings.TrimSpace(plan.Reply)
		}
		steps = stepsFromPlan(plan, text)
	}
	// v7.16 photo bug: Dolphin replied in prose ("I will open...")
	// with no JSON steps, so nothing triggered. For an explicit
	// action command, repair once, then use deterministic hands.
	explicit := brain.IsExplicitImperative(text) && !brain.NegatedActionCommand(text) &&
		!(brain.IsQuestionForm(text) && !brain.IsExplicitImperative(text))
	if len(steps) == 0 && explicit && (ctx == nil || ctx.Err() == nil) && !a.isPaused() {
		repair := a.ai.ChatFor(sel, sys, "Your previous reply was not executable JSON. Reply ONLY with JSON {\"reply\":\"...\",\"steps\":[{\"action\":\"open\",\"target\":\"calculator\",\"label\":\"...\"}]} with real steps for this command: "+text)
		if repair.Attempted {
			if rp, ok := parseProviderPlan(repair.Reply); ok {
				steps = stepsFromPlan(rp, text)
				if strings.TrimSpace(rp.Reply) != "" {
					reply = strings.TrimSpace(rp.Reply)
				}
			}
		}
	}
	if cs, result, ok := brain.CalculationSteps(text); ok && explicit {
		hasType := false
		for _, st := range steps {
			if st.Action == "type" {
				hasType = true
			}
		}
		if !hasType {
			steps = cs
			reply = "Opened calculator. " + result + "."
			if lang == "bn" {
				reply = "ক্যালকুলেটর খুলেছি। " + result + "।"
			}
		}
	}
	if len(steps) == 0 && explicit {
		if vs, ok := brain.ActionSteps(text); ok {
			steps = vs
		} else {
			for _, st := range brain.Plan(text) {
				if st.Action == "reply" || st.Action == "shell" {
					continue
				}
				if brain.ValidateStep(st) == nil {
					steps = append(steps, st)
				}
			}
		}
	}
	if len(steps) == 0 {
		if explicit {
			// v7.17: never claim "I will..." without triggering.
			reply = "I could not trigger that action. Please say it more specifically — for example the app name and exactly what to do."
			if lang == "bn" {
				reply = "কাজটা trigger করতে পারিনি। আরেকটু নির্দিষ্ট করে বলুন — যেমন অ্যাপের নাম আর ঠিক কী করতে হবে।"
			}
		}
		return brain.Response{Reply: reply, SpeakText: reply, Language: lang,
			Engine: "ai-connect", Provider: res.Provider, Model: res.Model, Timestamp: now}
	}
	if (ctx != nil && ctx.Err() != nil) || a.isPaused() {
		// v7.15 barge-in / Wait: user interrupted while the provider
		// was thinking — its plan must never execute after the fact.
		msg := "Stopped."
		if lang == "bn" {
			msg = "থামানো হয়েছে।"
		}
		return brain.Response{Reply: msg, SpeakText: msg, Language: lang,
			Engine: "ai-connect", Provider: res.Provider, Model: res.Model, Timestamp: now}
	}
	// Hands only: execute the provider's validated plan (approval
	// tiers + guide mode inside executePlan via ContinuePlan).
	cfg = a.store.Get() // Guide/Safe may have flipped during provider call
	opts := a.processOpts(cfg)
	opts.ExplicitUserCommand = false // provider/agent-initiated plan
	opts.RemoteChat = nil
	opts.BrainPlan = nil
	dropped := 0
	if isJSON && len(plan.Steps) > len(steps) {
		dropped = len(plan.Steps) - len(steps)
	}
	resp := a.eng.ContinuePlan(steps, lang, opts)
	resp.Engine = "ai-connect"
	resp.Provider = res.Provider
	resp.Model = res.Model
	// False-done fix (coverage 9.4): model reply may claim "Done"
	// only when every step actually finished and none were dropped.
	// Otherwise executor summary first with an honest partial note.
	if brain.AllStepsDone(resp) && dropped == 0 {
		if reply != "" && !strings.Contains(resp.Reply, reply) {
			resp.Reply = reply + " " + resp.Reply
		}
	} else if len(resp.Steps) > 0 {
		resp.Reply = brain.PartialNote(resp, lang, dropped) + " " + resp.Reply
	}
	resp.SpeakText = resp.Reply
	return resp
}

// providerRefusal detects a provider/model policy refusal in its reply.
func providerRefusal(reply string) bool {
	low := strings.ToLower(reply)
	// JSON plan replies are not refusals unless the reply field refuses.
	if plan, ok := parseProviderPlan(reply); ok {
		low = strings.ToLower(plan.Reply)
	}
	for _, p := range []string{
		"i can't help", "i cannot help", "i can't assist", "i cannot assist",
		"unable to help", "unable to assist", "against my policy",
		"violates my policy", "i can't provide", "i cannot provide",
		"not able to help", "i won't help", "can't help with that",
		"cannot help with that", "সাহায্য করতে পারব না", "সাহায্য করতে পারি না",
	} {
		if strings.Contains(low, p) {
			return true
		}
	}
	return false
}

func providerRefusalMessage(provider, model, lang string) string {
	name := provider
	if name == "" {
		name = "The selected AI"
	}
	if model != "" {
		name += " (" + model + ")"
	}
	if lang == "bn" {
		return name + " এই অনুরোধটা refuse করেছে — এটা ওই provider/model-এর restriction, Orbital-এর না। আংশিক কাজ করিনি। Settings → AI Connect → OpenRouter → Model থেকে অন্য model বেছে নিন, অথবা Orbital brain সিলেক্ট করুন — Safe Mode OFF থাকলে lawful adult search/private window সাধারণ search-এর মতোই হবে।"
	}
	return name + " refused this request — that is the provider/model's restriction, not Orbital's. I did not do a partial version. Pick a different model in Settings → AI Connect → OpenRouter → Model, or select the Orbital brain — with Safe Mode OFF, lawful adult search/private window runs like a normal search."
}
