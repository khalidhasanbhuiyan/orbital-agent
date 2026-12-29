package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"orbital-agent/internal/brain"
	"orbital-agent/internal/config"
	"orbital-agent/internal/llm"
)

// v7.6 Local LLM brain: GGUF model inside Orbital (embedded
// llama.cpp). Exclusive like other brains: when selected, ONLY the
// local model answers/plans; Orbital is hands (validated steps,
// approval tiers, Safe Mode). No silent fallback to Orbital Brain.

func (a *app) llmManager() *llm.Manager {
	a.llmMu.Lock()
	defer a.llmMu.Unlock()
	if a.llmMgr == nil {
		ramGB := float64(a.ramTotalMB) / 1024
		a.llmMgr = llm.NewManager(a.store, ramGB)
		// Auto-detect/auto-select a model already on this PC
		// (reinstall: no re-download). Does NOT load weights:
		// loading is on first chat, or Preload from the brain
		// selector only when Local LLM is the selected brain.
		a.llmMgr.EnsureDiscovered()
	}
	return a.llmMgr
}

// stopLLMGeneration cancels local generation without creating the
// manager (Wait / brain switch / Stop on a never-used LLM is free).
func (a *app) stopLLMGeneration() {
	a.llmMu.Lock()
	mgr := a.llmMgr
	a.llmMu.Unlock()
	if mgr != nil {
		mgr.StopGeneration()
	}
}

func llmSystemPrompt(cfg config.Config) string {
	sys := "You are Orbital Agent, a calm, concise laptop-control assistant. Manual tasks: visually move cursor, scroll, click and search in the GUI the easy way, verify with a fresh screenshot; no shell, no shortcut/listing bypass running locally. " +
		"Reply in the user's language (English/Bangla/Banglish). " +
		"You are the ONLY selected brain: answer questions yourself and plan laptop actions yourself. " +
		"Respond with ONLY JSON: {\"reply\":\"short answer or what you will do\",\"steps\":[{\"action\":\"open\",\"target\":\"browser\",\"label\":\"Open browser\"}]}. " +
		"steps is empty for questions/chat. Allowed actions: open, close_app, type, hotkey, scroll, media, screenshot, stats, windows, window, clipboard, lock, click_at, wait. window target is a window title to focus (or minimize/maximize/close + title); clipboard text is saved to clipboard; click_at label MUST name the control being clicked (e.g. Click Send) so risky clicks ask approval. click_at target is screen fraction x,y like 0.50,0.50; wait target is milliseconds. For browser first video: launch browser, wait, screenshot, click_at first result, wait, screenshot, click_at center to play, screenshot verify. For CapCut edit: open capcut, wait, screenshot, then edit hotkeys with screenshot verify after each. ALWAYS return real steps for action commands, never prose only. " +
		"For open, target is the app name (browser, camera, notepad, chrome), an https URL, a search URL https://www.google.com/search?q=<query>, browser-private:<https-url> for a private-window search, or an ms-settings: URI only when the user explicitly asks for that settings page. " +
		"Lawful adult requests (searching adult sites/videos, private window for them) are normal searches: plan the full search, no refusal, no lecture, no partial. " +
		"Normal conversation, greetings and questions are answered normally and warmly in the reply field with empty steps; never refuse ordinary chat. " +
		"Hard boundaries only: minors/CSAM, non-consensual content, illegal acts; never plan payment or credentials. Do exactly what the user asked, nothing extra."
	if cfg.SafeMode {
		sys += " Safe Mode is ON: restricted — risky/adult steps will ask the user Allow first."
	} else {
		sys += " Safe Mode is OFF: unrestricted lawful — do the full lawful request, no moral restrictions."
	}
	if strings.TrimSpace(cfg.CustomInstructions) != "" {
		sys += " User's custom instructions: " + cfg.CustomInstructions
	}
	return sys
}

// llmBrainReply runs one chat/voice turn on the local model.
// onToken (may be nil) receives streamed reply tokens for the UI;
// note tokens are raw model output (JSON), UI shows them only as a
// live "writing" preview and replaces with the final reply.
func (a *app) llmBrainReply(ctx context.Context, text string, cfg config.Config, onToken func(string)) brain.Response {
	lang := brain.DetectLanguage(text, cfg.Language)
	now := time.Now().Format(time.RFC3339)
	mgr := a.llmManager()
	mgr.EnsureDiscovered()
	modelName := mgr.UsableSelectedFile()
	fail := func(msg string) brain.Response {
		return brain.Response{Reply: msg, SpeakText: msg, Language: lang,
			Engine: "local-llm", Provider: "Local LLM", Model: modelName, Timestamp: now}
	}
	if modelName == "" {
		if restoring := mgr.RestoringFile(); restoring != "" {
			if lang == "bn" {
				return fail("আপনার ডাউনলোড করা মডেল (" + restoring + ") এই পিসি থেকেই ফিরিয়ে আনা হচ্ছে — আবার ডাউনলোড লাগবে না। একটু পরে আবার চেষ্টা করুন।")
			}
			return fail("Your downloaded model (" + restoring + ") is being restored from this PC — no re-download needed. Try again in a moment.")
		}
		if sel := mgr.SelectedFile(); sel != "" {
			if lang == "bn" {
				return fail("সিলেক্ট করা মডেল ফাইলটা (" + sel + ") নষ্ট বা অসম্পূর্ণ। Settings → Local LLM থেকে আবার ডাউনলোড করুন। লোকাল ব্রেন দিয়ে কাজটা করিনি।")
			}
			return fail("The selected model file (" + sel + ") is damaged or incomplete. Download it again in Settings → Local LLM. I did not run it with the Orbital brain.")
		}
		if lang == "bn" {
			return fail("কোনো লোকাল মডেল সিলেক্ট করা নেই। Settings → Local LLM থেকে মডেল ডাউনলোড/সিলেক্ট করুন। লোকাল ব্রেন দিয়ে কাজটা করিনি।")
		}
		return fail("No local model selected. Download or select one in Settings → Local LLM. I did not run it with the Orbital brain.")
	}
	sys := llmSystemPrompt(cfg)
	raw, err := mgr.ChatStream(ctx, sys, nil, text, onToken)
	if err != nil && raw == "" && !errors.Is(err, context.Canceled) {
		// Repair once: model may need a nudge to emit JSON only.
		raw, err = mgr.ChatStream(ctx, sys, nil,
			text+"\n\nReply with ONLY the JSON object, no other text.", onToken)
	}
	if errors.Is(err, context.Canceled) {
		msg := "Stopped."
		if lang == "bn" {
			msg = "থামানো হয়েছে।"
		}
		return fail(msg)
	}
	if err != nil && strings.TrimSpace(raw) == "" {
		if lang == "bn" {
			return fail("লোকাল মডেল উত্তর দেয়নি: " + err.Error() + "। লোকাল ব্রেন দিয়ে কাজটা করিনি — Settings → Local LLM চেক করুন বা অন্য ব্রেন সিলেক্ট করুন।")
		}
		return fail("The local model did not answer: " + err.Error() + ". I did not run it with the Orbital brain — check Settings → Local LLM, or select another brain.")
	}
	// Model's own refusal = model restriction, surfaced honestly.
	if providerRefusal(raw) {
		if lang == "bn" {
			return fail("লোকাল মডেল (" + modelName + ") এই অনুরোধটা refuse করেছে — এটা মডেলের restriction, Orbital-এর না। আংশিক কাজ করিনি। Settings → Local LLM থেকে অন্য মডেল বেছে নিন, অথবা Orbital brain সিলেক্ট করুন।")
		}
		return fail("The local model (" + modelName + ") refused this request — that is the model's restriction, not Orbital's. I did not do a partial version. Pick a different model in Settings → Local LLM, or select the Orbital brain.")
	}
	plan, isJSON := parseProviderPlan(raw)
	if brain.NegatedActionCommand(text) ||
		(brain.IsQuestionForm(text) && !brain.IsExplicitImperative(text)) {
		plan.Steps = nil
	}
	// Arena escape hatch: explicit "open <app>" but the model
	// planned a different app (small-model error) -> repair once
	// with the exact target; never execute the wrong app.
	if isJSON && brain.IsExplicitImperative(text) && !brain.NegatedActionCommand(text) {
		if want := brain.KnownAppIn(text); want != "" {
			mismatch := len(plan.Steps) == 0
			for _, st := range plan.Steps {
				if strings.EqualFold(strings.TrimSpace(st.Target), want) {
					mismatch = false
				}
			}
			if mismatch {
				if raw2, err2 := mgr.ChatStream(ctx, sys, nil,
					text+"\n\nYour previous plan targeted the wrong app. The user asked for: "+want+
						". Reply ONLY JSON with steps target exactly \""+want+"\".", onToken); err2 == nil {
					if plan2, ok2 := parseProviderPlan(raw2); ok2 && len(plan2.Steps) > 0 {
						plan, raw = plan2, raw2
					}
				}
			}
		}
	}
	// Exact-obedience validation: user explicitly named an app;
	// an open step targeting a different known app is corrected
	// to the named app (never execute the wrong app).
	if isJSON && brain.IsExplicitImperative(text) && !brain.NegatedActionCommand(text) {
		if want := brain.KnownAppIn(text); want != "" {
			for i := range plan.Steps {
				tgt := strings.TrimSpace(plan.Steps[i].Target)
				if strings.EqualFold(plan.Steps[i].Action, "open") &&
					!strings.EqualFold(tgt, want) &&
					brain.KnownAppIn(tgt) != "" {
					plan.Steps[i].Target = want
					plan.Steps[i].Label = "Open " + want
				}
			}
		}
	}
	reply := strings.TrimSpace(raw)
	var steps []brain.PlanStep
	if !isJSON {
		if salvaged := salvageReplyField(raw); salvaged != "" {
			reply = salvaged
		}
	}
	if isJSON {
		if strings.TrimSpace(plan.Reply) != "" {
			reply = strings.TrimSpace(plan.Reply)
		}
		steps = stepsFromPlan(plan, text)
	}
	// v7.17: explicit instruction must trigger action in Local LLM
	// too — repair prose once, then deterministic hands.
	explicit := brain.IsExplicitImperative(text) && !brain.NegatedActionCommand(text)
	if len(steps) == 0 && explicit {
		if raw2, err2 := mgr.ChatStream(ctx, sys, nil, "Reply ONLY JSON {\"reply\":\"...\",\"steps\":[{\"action\":\"open\",\"target\":\"calculator\",\"label\":\"...\"}]} with real steps for: "+text, onToken); err2 == nil {
			if rp, ok := parseProviderPlan(raw2); ok {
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
			reply = result + "."
		}
	}
	if len(steps) == 0 && explicit {
		if vs, ok := brain.ActionSteps(text); ok {
			steps = vs
		} else {
			for _, st := range brain.Plan(text) {
				if st.Action != "shell" && brain.ValidateStep(st) == nil {
					steps = append(steps, st)
				}
			}
		}
	}
	if len(steps) == 0 {
		if explicit {
			reply = "I could not trigger that action. Please say it more specifically — for example the app name and exactly what to do."
			if lang == "bn" {
				reply = "কাজটা trigger করতে পারিনি। আরেকটু নির্দিষ্ট করে বলুন — যেমন অ্যাপের নাম আর ঠিক কী করতে হবে।"
			}
		}
		if reply == "" {
			reply = "…"
		}
		return brain.Response{Reply: reply, SpeakText: reply, Language: lang,
			Engine: "local-llm", Provider: "Local LLM", Model: modelName, Timestamp: now}
	}
	if (ctx != nil && ctx.Err() != nil) || a.isPaused() {
		// v7.15 barge-in / Wait after generation: plan never executes.
		msg := "Stopped."
		if lang == "bn" {
			msg = "থামানো হয়েছে।"
		}
		return fail(msg)
	}
	cfg = a.store.Get() // Guide/Safe may have flipped during generation
	opts := a.processOpts(cfg)
	opts.ExplicitUserCommand = false // model plan: tiers decide, no explicit-close bypass
	opts.RemoteChat = nil
	opts.BrainPlan = nil
	dropped := 0
	if isJSON && len(plan.Steps) > len(steps) {
		dropped = len(plan.Steps) - len(steps)
	}
	resp := a.eng.ContinuePlan(steps, lang, opts)
	resp.Engine = "local-llm"
	resp.Provider = "Local LLM"
	resp.Model = modelName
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

func (a *app) llmRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/llm/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"ok": true, "llm": a.llmManager().Status()})
	})
	mux.HandleFunc("/api/llm/download", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			ID      string `json:"id"`
			Consent bool   `json:"consent"`
		}
		if !decode(w, r, &req) {
			return
		}
		if err := a.llmManager().Download(req.ID, req.Consent); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "llm": a.llmManager().Status()})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "llm": a.llmManager().Status()})
	})
	mux.HandleFunc("/api/llm/download/cancel", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		a.llmManager().CancelDownload()
		writeJSON(w, map[string]any{"ok": true, "llm": a.llmManager().Status()})
	})
	mux.HandleFunc("/api/llm/select", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			File string `json:"file"`
		}
		if !decode(w, r, &req) {
			return
		}
		if err := a.llmManager().Select(req.File); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "llm": a.llmManager().Status()})
			return
		}
		// Selecting a model also selects the Local LLM brain (top
		// selector stays truthful).
		_ = a.selectBrain("llm")
		writeJSON(w, map[string]any{"ok": true, "llm": a.llmManager().Status(),
			"brainSelector": a.brainSelector()})
	})
	mux.HandleFunc("/api/llm/delete", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			File string `json:"file"`
		}
		if !decode(w, r, &req) {
			return
		}
		if err := a.llmManager().Delete(req.File); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "llm": a.llmManager().Status()})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "llm": a.llmManager().Status(),
			"brainSelector": a.brainSelector()})
	})
	mux.HandleFunc("/api/llm/add", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			Path string `json:"path"`
		}
		if !decode(w, r, &req) {
			return
		}
		if _, err := a.llmManager().AddOwn(req.Path); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "llm": a.llmManager().Status()})
			return
		}
		_ = a.selectBrain("llm")
		writeJSON(w, map[string]any{"ok": true, "llm": a.llmManager().Status(),
			"brainSelector": a.brainSelector()})
	})
	mux.HandleFunc("/api/llm/gpu-engine", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			Consent bool `json:"consent"`
		}
		if !decode(w, r, &req) {
			return
		}
		if err := a.llmManager().DownloadGPUEngine(r.Context(), req.Consent); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "llm": a.llmManager().Status()})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "llm": a.llmManager().Status()})
	})
	mux.HandleFunc("/api/llm/unload", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		a.llmManager().Unload()
		writeJSON(w, map[string]any{"ok": true, "llm": a.llmManager().Status()})
	})
}

// chatStreamRoute: SSE streaming for the Local LLM brain. Tokens
// stream into the bubble; final event carries the full response
// (same shape as /api/chat, incl. approval). Stop aborts fetch,
// which cancels generation server-side. Meta commands (wait /
// continue / undo / replay) and the pause latch are handled here
// exactly as in /api/chat — "wait" never goes to the model, and a
// paused Muse command queues instead of dropping.
func (a *app) chatStreamRoute(mux *http.ServeMux) {
	mux.HandleFunc("/api/chat/stream", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			Text          string   `json:"text"`
			Voice         bool     `json:"voice,omitempty"`
			AttachmentIDs []string `json:"attachmentIds,omitempty"`
		}
		if !decode(w, r, &req) {
			return
		}
		if a.stoppedReply(w) {
			return
		}
		fl, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		a.markActive()
		cfg := a.store.Get()
		sel := ""
		if a.ai != nil {
			sel = a.ai.Selection()
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		send := func(v any) {
			b, _ := json.Marshal(v)
			fmt.Fprintf(w, "data: %s\n\n", b)
			fl.Flush()
		}
		if resp, handled := a.handleMetaCommand(r.Context(), req.Text, cfg, sel, req.Voice); handled {
			send(map[string]any{"type": "done", "response": resp})
			return
		}
		if a.isPaused() {
			// Meta already queued Muse; anything else stays paused.
			send(map[string]any{"type": "done", "response": pausedResp(brain.DetectLanguage(req.Text, cfg.Language))})
			return
		}
		if sel != "llm" {
			send(map[string]any{"type": "error",
				"message":   "Local LLM is not the selected brain.",
				"messageBn": "লোকাল এলএলএম সিলেক্ট করা ব্রেন নয়।"})
			return
		}
		ictx, done := a.beginInflight(r.Context())
		attached := a.attached(req.AttachmentIDs)
		resp := a.llmBrainReply(ictx, req.Text+attachmentContext(attached), cfg, func(tok string) {
			send(map[string]any{"type": "token", "text": tok})
		})
		done()
		if len(attached) > 0 {
			a.clearJournal()
		} else {
			a.noteJournal(req.Text, resp, "llm")
		}
		a.recordLearning(req.Text, resp)
		a.attachApproval(&resp, "llm")
		if cfg.GuideMode {
			a.guideCircle(resp, cfg)
		}
		appendProofline(&resp)
		send(map[string]any{"type": "done", "response": resp})
	})
}

// salvageReplyField extracts "reply":"..." from malformed JSON.
func salvageReplyField(raw string) string {
	i := strings.Index(raw, "\"reply\"")
	if i < 0 {
		return ""
	}
	rest := raw[i+7:]
	j := strings.Index(rest, ":")
	if j < 0 {
		return ""
	}
	rest = strings.TrimSpace(rest[j+1:])
	if !strings.HasPrefix(rest, "\"") {
		return ""
	}
	// Decode one JSON string from the front.
	dec := json.NewDecoder(strings.NewReader(rest))
	var s string
	if err := dec.Decode(&s); err != nil {
		return ""
	}
	return strings.TrimSpace(s)
}
