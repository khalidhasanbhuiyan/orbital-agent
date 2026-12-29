package main

// v7.27 alternatives pass (Freefall/Opensky/Dive Makeup/Anil/Valen/
// Steelman/ThinkFlowLab — ideas only, own code, see
// docs/SKYDIVE-ALTERNATIVES.md + NOTICE files): undo/replay journal,
// voice Wait/Continue pause, doctor self-check, subscription CLI
// brains (Codex/Claude Code, tools off, plan-only), guide circle.
//
// Functionality-audit + Arena P0 hardening (same files, no version
// bump): pause cancels in-flight work (context + engine stop checks),
// paused Muse commands queue instead of dropping, replay/undo are
// pinned to the brain that did the task, Continue revalidates the
// screen/state within a bound (Safe Return), doctor probes are
// truthful incl. DPI/multi-monitor + regression invariants, replies
// carry a Proofline evidence line, and Privacy Lens exposes the
// share-preview state without taking a capture.

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"orbital-agent/internal/brain"
	"orbital-agent/internal/config"
	"orbital-agent/internal/security"
	"orbital-agent/internal/system"
	"orbital-agent/internal/ui"
)

// pauseRevalidateBound: Continue only resumes the paused context
// when the pause is younger than this AND the screen/active window
// still match the pause snapshot. Older or changed state is stale:
// the latch clears but nothing auto-resumes — the user repeats the
// command against the current screen (voice-wait revalidation).
const pauseRevalidateBound = 5 * time.Minute

// --- journal (undo/replay), pinned to the brain that did the task ---

func (a *app) recordJournal(text string, resp brain.Response, brainID string) {
	if strings.TrimSpace(text) == "" || len(resp.Steps) == 0 {
		return
	}
	a.metaMu.Lock()
	a.journalText = text
	a.journalSteps = append([]brain.PlanStep(nil), resp.Steps...)
	a.journalBrain = brainID
	a.metaMu.Unlock()
}

func (a *app) clearJournal() {
	a.metaMu.Lock()
	a.journalText, a.journalSteps, a.journalBrain = "", nil, ""
	a.metaMu.Unlock()
}

// noteJournal is called for every brain path: a task with steps is
// journaled under its brain; a no-step task on a DIFFERENT brain
// makes the old journal stale, so it is cleared rather than letting
// undo/replay act on a previous brain's task.
func (a *app) noteJournal(text string, resp brain.Response, brainID string) {
	if len(resp.Steps) > 0 {
		a.recordJournal(text, resp, brainID)
		return
	}
	a.metaMu.Lock()
	stale := a.journalBrain != "" && brainID != "" && a.journalBrain != brainID
	a.metaMu.Unlock()
	if stale {
		a.clearJournal()
	}
}

// mergeJournalSteps folds approval-continuation step outcomes back
// into the journal so undo sees steps that finished after Allow.
func (a *app) mergeJournalSteps(resp brain.Response, brainID string) {
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	if a.journalBrain != brainID {
		return
	}
	for _, st := range resp.Steps {
		for i := range a.journalSteps {
			js := &a.journalSteps[i]
			if js.Action == st.Action && js.Target == st.Target && js.Text == st.Text &&
				js.Status != "done" && st.Status == "done" {
				js.Status = "done"
				break
			}
		}
	}
}

func (a *app) isPaused() bool {
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	return a.pausedLatch
}

// --- in-flight registry: Wait / brain-switch / Stop cancel work ---

// beginInflight registers a cancellable chat/stream turn. Wait, a
// brain switch and Stop cancel every registered turn; the done func
// unregisters and releases a held engine stop once work has drained.
func (a *app) beginInflight(ctx context.Context) (context.Context, func()) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	a.inflightMu.Lock()
	if a.inflight == nil {
		a.inflight = map[uint64]context.CancelFunc{}
	}
	a.inflightSeq++
	id := a.inflightSeq
	a.inflight[id] = cancel
	a.inflightMu.Unlock()
	return ctx, func() {
		a.inflightMu.Lock()
		delete(a.inflight, id)
		a.inflightMu.Unlock()
		cancel()
		a.maybeReleaseEngineStop()
	}
}

func (a *app) inflightCount() int {
	a.inflightMu.Lock()
	defer a.inflightMu.Unlock()
	return len(a.inflight)
}

func (a *app) cancelInflight() {
	a.inflightMu.Lock()
	cancels := make([]context.CancelFunc, 0, len(a.inflight))
	for _, c := range a.inflight {
		cancels = append(cancels, c)
	}
	a.inflightMu.Unlock()
	for _, c := range cancels {
		c()
	}
}

// holdEngineStop stops the local engine between plan steps (its
// isStopped checks) until in-flight work drains and neither the
// pause latch nor the Stop latch is holding it.
func (a *app) holdEngineStop() {
	if a.eng != nil {
		a.eng.StopAll()
	}
	a.metaMu.Lock()
	a.engStopHeld = true
	a.metaMu.Unlock()
}

func (a *app) maybeReleaseEngineStop() {
	a.metaMu.Lock()
	held, paused := a.engStopHeld, a.pausedLatch
	a.metaMu.Unlock()
	if !held || paused || system.IsStopped() || a.inflightCount() > 0 {
		return
	}
	if a.eng != nil {
		a.eng.ResetStop()
	}
	a.metaMu.Lock()
	a.engStopHeld = false
	a.metaMu.Unlock()
}

// cancelInFlightWork is the shared Wait / brain-switch / Stop core:
// registered chat contexts, provider request, local LLM generation,
// CLI child processes and pending approvals all die, and the local
// engine stops between steps. Nothing from the old context can
// execute after the fact.
func (a *app) cancelInFlightWork() {
	a.cancelInflight()
	if a.ai != nil {
		a.ai.CancelInFlight()
	}
	a.stopLLMGeneration()
	a.cancelCLIBrains()
	if a.approvals != nil {
		a.approvals.BumpEpoch()
	}
	a.holdEngineStop()
	a.maybeReleaseEngineStop() // no-op while paused/stopped/in-flight
}

// waitContinueCommand: exact short commands only (EN/BN/roman), so
// normal chat containing "wait" never pauses anything.
func waitContinueCommand(text string) string {
	t := strings.ToLower(strings.TrimSpace(strings.Trim(text, ".!?।")))
	switch t {
	case "wait", "pause", "hold on", "থামো", "অপেক্ষা করো", "thamo", "opekkha koro", "wait koro":
		return "wait"
	case "continue", "resume", "go on", "চালিয়ে যাও", "আবার শুরু করো", "chaliye jao", "continue koro", "resume koro":
		return "continue"
	case "undo", "undo last", "undo that", "আন্ডু", "আন্ডু করো", "undo koro", "ferot nao", "ফেরত নাও":
		return "undo"
	case "replay", "replay last", "do it again", "আবার করো", "abar koro", "replay koro":
		return "replay"
	}
	return ""
}

func respText(lang, en, bn string) brain.Response {
	msg := en
	if lang == "bn" {
		msg = bn
	}
	return brain.Response{Reply: msg, SpeakText: msg, Language: lang, Engine: "orbital-builtin",
		Timestamp: time.Now().Format(time.RFC3339)}
}

func pausedResp(lang string) brain.Response {
	return respText(lang, "Paused. Say \"continue\" and I will go on.",
		"থামানো আছে। \"চালিয়ে যাও\" বললেই আবার শুরু করব।")
}

// handleMetaCommand returns handled=true for wait/continue/undo/replay
// and for any command while paused (except continue/undo). While
// paused, a normal Muse command is QUEUED (delivery is held in
// nextMuseCommand until Continue), never dropped.
func (a *app) handleMetaCommand(ctx context.Context, text string, cfg config.Config, sel string, voice bool) (brain.Response, bool) {
	lang := brain.DetectLanguage(text, cfg.Language)
	cmd := waitContinueCommand(text)
	paused := a.isPaused()
	if paused && cmd == "" {
		if sel == "muse" {
			resp := a.museBrainReply(text, cfg.Language, voice)
			if resp.PendingMuseID != "" {
				if lang == "bn" {
					resp.Reply = "থামানো আছে — Muse-এর জন্য রাখা হয়েছে, \"চালিয়ে যাও\" বললে যাবে।"
				} else {
					resp.Reply = "Paused — queued for Muse; it will go when you say \"continue\"."
				}
				resp.SpeakText = resp.Reply
			}
			return resp, true
		}
		return pausedResp(lang), true
	}
	if paused && cmd != "continue" && cmd != "undo" && cmd != "wait" {
		return pausedResp(lang), true
	}
	switch cmd {
	case "wait":
		stats := system.SafeStats()
		a.metaMu.Lock()
		a.pausedLatch = true
		a.pausedAt = time.Now()
		a.pauseWindow = stats.ActiveWindow
		a.pauseScreenW, a.pauseScreenH = stats.ScreenWidth, stats.ScreenHeight
		a.metaMu.Unlock()
		a.cancelInFlightWork() // in-flight turn/plan/CLI/LLM/approvals stop now
		return respText(lang, "Paused. Say \"continue\" when ready.", "থামলাম। তৈরি হলে \"চালিয়ে যাও\" বলুন।"), true
	case "continue":
		a.metaMu.Lock()
		was, at := a.pausedLatch, a.pausedAt
		win, sw, sh := a.pauseWindow, a.pauseScreenW, a.pauseScreenH
		a.pausedLatch = false
		a.pausedAt = time.Time{}
		a.pauseWindow, a.pauseScreenW, a.pauseScreenH = "", 0, 0
		a.metaMu.Unlock()
		if !was {
			return respText(lang, "I was not paused.", "আমি থামানো ছিলাম না।"), true
		}
		// Safe Return revalidation (bound): only resume the paused
		// context when it is fresh and the screen/window still
		// match. Stale or changed state never auto-resumes work
		// against a screen the user may no longer be looking at.
		stats := system.SafeStats()
		stale := at.IsZero() || time.Since(at) > pauseRevalidateBound
		screenChanged := (sw > 0 && stats.ScreenWidth > 0 && (sw != stats.ScreenWidth || sh != stats.ScreenHeight))
		windowChanged := win != "" && stats.ActiveWindow != "" && win != stats.ActiveWindow
		a.maybeReleaseEngineStop()
		if stale || screenChanged || windowChanged {
			a.clearJournal() // last task no longer matches this screen
			return respText(lang,
				"Back on — but the screen/state changed while paused, so I did not resume the old task. Please say the command again.",
				"আবার চালু — কিন্তু থামানো থাকার সময় স্ক্রিন/অবস্থা বদলে গেছে, তাই পুরনো কাজটা আবার শুরু করিনি। কমান্ডটা আবার বলুন।"), true
		}
		return respText(lang, "Continuing.", "আবার শুরু করছি।"), true
	case "undo":
		if cfg.ControlMode == "guide" || cfg.ControlMode == "readonly" {
			return respText(lang, "Undo is off in Guide/Read-only mode.", "গাইড/রিড-অনলি মোডে আন্ডু বন্ধ।"), true
		}
		a.metaMu.Lock()
		steps, jBrain := a.journalSteps, a.journalBrain
		a.metaMu.Unlock()
		if jBrain != "" && sel != "" && jBrain != sel {
			return respText(lang,
				"That task was done by the "+jBrain+" brain. Select it again to undo, or repeat the command here.",
				"ওই কাজটা "+jBrain+" ব্রেন করেছে। আন্ডু করতে সেটা আবার সিলেক্ট করুন, অথবা এখানে কমান্ডটা আবার বলুন।"), true
		}
		reversible := false
		for _, st := range steps {
			if st.Status == "done" && (st.Action == "type" || st.Action == "hotkey" || st.Action == "clipboard") {
				reversible = true
			}
		}
		if !reversible {
			return respText(lang, "Nothing reversible to undo from the last task.",
				"শেষ কাজের ফেরত নেওয়ার মতো কিছু নেই।"), true
		}
		res := a.dispatchAllowPaused("hotkey", "ctrl+z", func() system.ActionResult { return system.PressHotkey("ctrl+z") })
		if res.OK {
			return respText(lang, "Undone (Ctrl+Z).", "আন্ডু হয়েছে (Ctrl+Z)।"), true
		}
		return respText(lang, "Undo failed: "+res.Message, "আন্ডু হয়নি: "+res.MessageBN), true
	case "replay":
		a.metaMu.Lock()
		last, jBrain, running := a.journalText, a.journalBrain, a.replayRunning
		if last != "" && !running && (jBrain == "" || sel == "" || jBrain == sel) {
			a.replayRunning = true
		}
		a.metaMu.Unlock()
		if last == "" {
			return respText(lang, "Nothing to replay yet.", "আবার করার মতো কিছু নেই এখনো।"), true
		}
		if jBrain != "" && sel != "" && jBrain != sel {
			// Brain exclusivity: replay never runs another brain's
			// task through the local engine (or any other brain).
			return respText(lang,
				"That task was done by the "+jBrain+" brain. Select it again to replay, or repeat the command here.",
				"ওই কাজটা "+jBrain+" ব্রেন করেছে। আবার করতে সেটা আবার সিলেক্ট করুন, অথবা এখানে কমান্ডটা আবার বলুন।"), true
		}
		if running {
			return respText(lang, "Replay already running.", "রিপ্লে চলছে।"), true
		}
		defer func() { a.metaMu.Lock(); a.replayRunning = false; a.metaMu.Unlock() }()
		// Replay re-enters the SAME selected brain's normal pipeline:
		// approvals, guide/readonly, ask/dual all rechecked.
		ictx, done := a.beginInflight(ctx)
		defer done()
		resp := a.runSelectedBrain(ictx, last, last, a.store.Get(), sel, voice, false)
		return resp, true
	}
	return brain.Response{}, false
}

// --- Proofline: evidence line appended to action replies ---

// proofline is the one-line evidence summary (steps done/total,
// brain, approval state) appended to replies that ran steps, so a
// "done" claim always carries its proof. Idempotent.
func proofline(resp brain.Response, lang string) string {
	if len(resp.Steps) == 0 || strings.Contains(resp.Reply, "Proof:") || strings.Contains(resp.Reply, "প্রমাণ:") {
		return ""
	}
	done, failed, guide, blocked := 0, 0, 0, 0
	for _, st := range resp.Steps {
		switch st.Status {
		case "done":
			done++
		case "failed":
			failed++
		case "guide":
			guide++
		case "blocked":
			blocked++
		}
	}
	engine := resp.Engine
	if resp.Provider != "" {
		engine = resp.Provider
	}
	if engine == "" {
		engine = "orbital"
	}
	if lang == "bn" {
		line := fmt.Sprintf("প্রমাণ: %d/%d ধাপ হয়েছে · ব্রেন %s", done, len(resp.Steps), engine)
		if failed > 0 {
			line += fmt.Sprintf(" · %d হয়নি", failed)
		}
		if guide > 0 {
			line += fmt.Sprintf(" · %d গাইড", guide)
		}
		if blocked > 0 {
			line += fmt.Sprintf(" · %d বন্ধ", blocked)
		}
		if resp.NeedsApproval {
			line += " · অনুমতি অপেক্ষা করছে"
		}
		return line
	}
	line := fmt.Sprintf("Proof: %d/%d steps done · brain %s", done, len(resp.Steps), engine)
	if failed > 0 {
		line += fmt.Sprintf(" · %d failed", failed)
	}
	if guide > 0 {
		line += fmt.Sprintf(" · %d guide", guide)
	}
	if blocked > 0 {
		line += fmt.Sprintf(" · %d blocked", blocked)
	}
	if resp.NeedsApproval {
		line += " · approval waiting"
	}
	return line
}

func appendProofline(resp *brain.Response) {
	if line := proofline(*resp, resp.Language); line != "" {
		resp.Reply = strings.TrimSpace(resp.Reply + " " + line)
		resp.SpeakText = resp.Reply
	}
}

// --- Privacy Lens: share-preview state (no capture taken) ---

// sharePreviewState describes exactly what a capture/share would
// include right now, so the UI can preview scope before anything is
// captured. It never captures: state only.
func (a *app) sharePreviewState() map[string]any {
	cfg := config.Config{ShareScope: "full"}
	if a.store != nil {
		cfg = a.store.Get()
	}
	scope := cfg.ShareScope
	if scope == "" {
		scope = "full"
	}
	en, bn := "Full screen", "পুরো স্ক্রিন"
	switch scope {
	case "window":
		en, bn = "Only window: "+cfg.ShareWindow, "শুধু উইন্ডো: "+cfg.ShareWindow
		if cfg.ShareWindow == "" {
			en, bn = "Window scope, but no window chosen — capture fails closed", "উইন্ডো স্কোপ, কিন্তু উইন্ডো বাছা নেই — ক্যাপচার বন্ধ থাকবে"
		}
	case "area":
		en = fmt.Sprintf("Only area x=%d y=%d w=%d h=%d (of 1000)", cfg.ShareArea[0], cfg.ShareArea[1], cfg.ShareArea[2], cfg.ShareArea[3])
		bn = fmt.Sprintf("শুধু এলাকা x=%d y=%d w=%d h=%d (1000-এর মধ্যে)", cfg.ShareArea[0], cfg.ShareArea[1], cfg.ShareArea[2], cfg.ShareArea[3])
		if cfg.ShareArea[2] < 20 || cfg.ShareArea[3] < 20 {
			en += " — area too small, capture fails closed"
			bn += " — এলাকা খুব ছোট, ক্যাপচার বন্ধ থাকবে"
		}
	}
	return map[string]any{
		"scope": scope, "window": cfg.ShareWindow, "area": cfg.ShareArea,
		"description": en, "descriptionBn": bn,
		"paused": a.isPaused(), "stopped": system.IsStopped(),
		"captureTaken": false,
	}
}

// --- Guide overlay (circle / numbered steps / single-language note) ---

func guideStepLabel(st brain.PlanStep, lang string) string {
	label := st.Label
	if lang == "bn" && st.LabelBN != "" {
		label = st.LabelBN
	}
	if strings.TrimSpace(label) == "" {
		label = strings.TrimSpace(st.Action + " " + st.Target)
	}
	if strings.TrimSpace(label) == "" {
		if lang == "bn" {
			label = "এখানে করুন"
		} else {
			label = "Do it here"
		}
	}
	return label
}

func parseFractionTarget(s string) (float64, float64, bool) {
	parts := strings.Split(strings.TrimSpace(s), ",")
	if len(parts) != 2 {
		return 0, 0, false
	}
	fx, err1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	fy, err2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	if err1 != nil || err2 != nil || fx < 0 || fx > 1 || fy < 0 || fy > 1 {
		return 0, 0, false
	}
	return fx, fy, true
}

// guideOverlayCmd builds ONE overlay for all guide steps, in the
// reply language only (no EN-then-BN flash): numbered badges when
// several steps have click targets, a labelled circle for one, and
// a numbered note listing every step otherwise.
func guideOverlayCmd(resp brain.Response, cfg config.Config, screenW, screenH int) (ui.OverlayCmd, bool) {
	lang := resp.Language
	if lang == "" {
		lang = cfg.Language
	}
	var steps []brain.PlanStep
	for _, st := range resp.Steps {
		if st.Status == "guide" {
			steps = append(steps, st)
		}
	}
	if len(steps) == 0 {
		return ui.OverlayCmd{}, false
	}
	if screenW > 0 && screenH > 0 {
		var items []ui.OverlayItem
		for _, st := range steps {
			if st.Action != "click_at" && st.Action != "click" {
				continue
			}
			if fx, fy, ok := parseFractionTarget(st.Target); ok {
				items = append(items, ui.OverlayItem{
					Num: len(items) + 1,
					X:   int(fx * float64(screenW)), Y: int(fy * float64(screenH)),
					Label: guideStepLabel(st, lang),
				})
			}
		}
		if len(items) == len(steps) && len(items) > 1 {
			return ui.OverlayCmd{Kind: ui.OverlayNumbers, Items: items, DurationMS: 8000}, true
		}
		if len(items) == 1 && len(steps) == 1 {
			return ui.OverlayCmd{Kind: ui.OverlayCircle, X: items[0].X, Y: items[0].Y,
				Radius: 54, Text: items[0].Label, DurationMS: 6000}, true
		}
	}
	parts := make([]string, 0, len(steps))
	for i, st := range steps {
		if lang == "bn" {
			parts = append(parts, fmt.Sprintf("%d. %s", i+1, brain.GuideTextBN(st)))
		} else {
			parts = append(parts, fmt.Sprintf("%d. %s", i+1, brain.GuideTextEN(st)))
		}
	}
	return ui.OverlayCmd{Kind: ui.OverlayNote, Text: strings.Join(parts, " "), DurationMS: 8000}, true
}

func (a *app) guideCircle(resp brain.Response, cfg config.Config) {
	if a.uiMgr == nil {
		return
	}
	stats := system.SafeStats()
	if cmd, ok := guideOverlayCmd(resp, cfg, stats.ScreenWidth, stats.ScreenHeight); ok {
		_ = a.uiMgr.Overlay(cmd)
	}
}

// --- Doctor self-check (ThinkFlowLab idea, truthful probes) ---

type doctorCheck struct {
	Name     string `json:"name"`
	NameBN   string `json:"nameBn"`
	OK       bool   `json:"ok"`
	Detail   string `json:"detail"`
	DetailBN string `json:"detailBn"`
	Optional bool   `json:"optional,omitempty"`
}

func (a *app) doctor() map[string]any {
	cfg := config.Config{}
	if a.store != nil {
		cfg = a.store.Get()
	}
	stats := system.SafeStats()
	checks := []doctorCheck{}
	add := func(en, bn string, ok bool, detail, detailBN string, optional bool) {
		checks = append(checks, doctorCheck{en, bn, ok, detail, detailBN, optional})
	}
	add("Version", "সংস্করণ", config.Version != "", config.Version, config.Version, false)

	sel := "orbital"
	if a.ai != nil {
		sel = a.ai.Selection()
	}
	brainOK, brainDetail, brainDetailBN := true, sel, sel
	switch {
	case sel == "" || sel == "orbital":
		brainDetail, brainDetailBN = "orbital (built-in, offline)", "orbital (ভেতরের, অফলাইন)"
	case sel == "muse":
		state, connected := a.museBridgeState()
		brainOK = connected || (cfg.MusePaired && (state == "waiting" || state == "connected"))
		brainDetail = "muse: " + state
		brainDetailBN = "muse: " + state
		if cfg.MusePaired {
			brainDetail += ", paired"
			brainDetailBN += ", যুক্ত আছে"
		}
	case sel == "llm":
		usable := ""
		if a.store != nil {
			usable = a.llmManager().UsableSelectedFile()
		}
		brainOK = usable != ""
		brainDetail, brainDetailBN = "llm: "+usable, "llm: "+usable
		if !brainOK {
			brainDetail, brainDetailBN = "llm: no usable model selected", "llm: ব্যবহারযোগ্য মডেল বাছা নেই"
		}
	case sel == "codex-cli" || sel == "claude-cli":
		brainOK = cliBrainAvailable(sel)
		brainDetail, brainDetailBN = sel, sel
		if !brainOK {
			brainDetail += ": CLI not installed"
			brainDetailBN += ": CLI ইনস্টল নেই"
		}
	default: // provider
		brainOK = false
		brainDetail, brainDetailBN = sel+": not connected", sel+": সংযুক্ত নয়"
		if a.ai != nil {
			for _, p := range a.ai.Statuses() {
				if p.ID == sel && p.Connected {
					brainOK = true
					brainDetail, brainDetailBN = sel+": connected", sel+": সংযুক্ত"
				}
			}
		}
	}
	add("Brain", "ব্রেন", brainOK, brainDetail, brainDetailBN, false)

	modeOK := cfg.ControlMode == "do" || cfg.ControlMode == "guide" ||
		cfg.ControlMode == "readonly" || cfg.ControlMode == "background"
	safetyOK := cfg.SafetyLevel == "smart" || cfg.SafetyLevel == "ask" || cfg.SafetyLevel == ""
	add("Control mode", "কন্ট্রোল মোড", modeOK && safetyOK,
		cfg.ControlMode+" / safety "+cfg.SafetyLevel+" / safeMode "+strconv.FormatBool(cfg.SafeMode),
		cfg.ControlMode+" / সেফটি "+cfg.SafetyLevel+" / সেফ মোড "+strconv.FormatBool(cfg.SafeMode), false)
	add("Screen", "স্ক্রিন", stats.ScreenWidth > 0 && stats.ScreenHeight > 0,
		fmt.Sprintf("%dx%d", stats.ScreenWidth, stats.ScreenHeight),
		fmt.Sprintf("%dx%d", stats.ScreenWidth, stats.ScreenHeight), false)

	// DPI / multi-monitor probe: physical-pixel screen, cursor in
	// bounds, windows spanning beyond the primary (negative origin
	// or past the edge) mean extra monitors; the absolute-coordinate
	// regression probe must map virtual-desktop corners exactly.
	multi := false
	for _, w := range system.SafeWindows() {
		if w.X < 0 || w.Y < 0 || (stats.ScreenWidth > 0 && w.X+w.Width > stats.ScreenWidth+8) ||
			(stats.ScreenHeight > 0 && w.Y+w.Height > stats.ScreenHeight+8) {
			multi = true
		}
	}
	nx0, ny0 := system.NormalizeAbsolute(-1920, 0, -1920, 0, 3840, 1080)
	nx1, ny1 := system.NormalizeAbsolute(1919, 1079, -1920, 0, 3840, 1080)
	coordOK := nx0 == 0 && ny0 == 0 && nx1 == 65535 && ny1 == 65535
	dpiDetail := fmt.Sprintf("physical pixels %dx%d, multi-monitor=%v, coord-map ok=%v (PerMonitorV2 on Windows; OS DPI scale not reported)",
		stats.ScreenWidth, stats.ScreenHeight, multi, coordOK)
	dpiDetailBN := fmt.Sprintf("ফিজিক্যাল পিক্সেল %dx%d, মাল্টি-মনিটর=%v, কোঅর্ডিনেট ম্যাপ ঠিক=%v (Windows-এ PerMonitorV2; OS DPI স্কেল জানা যায়নি)",
		stats.ScreenWidth, stats.ScreenHeight, multi, coordOK)
	add("Display DPI/multi-monitor", "ডিসপ্লে DPI/মাল্টি-মনিটর",
		stats.ScreenWidth > 0 && coordOK, dpiDetail, dpiDetailBN, false)

	add("Memory", "মেমরি", stats.MemoryTotalMB > 0,
		fmt.Sprintf("%d/%d MB", stats.MemoryUsedMB, stats.MemoryTotalMB),
		fmt.Sprintf("%d/%d MB", stats.MemoryUsedMB, stats.MemoryTotalMB), false)
	_, codexErr := exec.LookPath("codex")
	_, claudeErr := exec.LookPath("claude")
	cliDetail := func(err error) (string, string) {
		if err == nil {
			return "found", "পাওয়া গেছে"
		}
		return "not installed", "ইনস্টল নেই"
	}
	d, dbn := cliDetail(codexErr)
	add("Codex CLI", "Codex CLI", codexErr == nil, d, dbn, sel != "codex-cli")
	d, dbn = cliDetail(claudeErr)
	add("Claude Code CLI", "Claude Code CLI", claudeErr == nil, d, dbn, sel != "claude-cli")

	voiceReady := a.whisper != nil && a.whisper.Status()["ready"] == true
	voiceDetail, voiceDetailBN := "ready", "প্রস্তুত"
	if !voiceReady {
		voiceDetail, voiceDetailBN = "model not ready (chat still works)", "মডেল প্রস্তুত নয় (চ্যাট চলবে)"
	}
	add("Voice model", "ভয়েস মডেল", voiceReady, voiceDetail, voiceDetailBN, true)

	preview := a.sharePreviewState()
	shareOK := true
	switch cfg.ShareScope {
	case "", "full":
	case "window":
		shareOK = cfg.ShareWindow != ""
	case "area":
		shareOK = cfg.ShareArea[2] > 0 && cfg.ShareArea[3] > 0
	default:
		shareOK = false
	}
	add("Share scope (Privacy Lens)", "শেয়ার স্কোপ (প্রাইভেসি লেন্স)", shareOK,
		fmt.Sprint(preview["description"]), fmt.Sprint(preview["descriptionBn"]), false)
	add("Paused", "থামানো (wait)", !a.isPaused(),
		map[bool]string{true: "not paused", false: "paused — say continue"}[!a.isPaused()],
		map[bool]string{true: "থামানো নয়", false: "থামানো — চালিয়ে যাও বলুন"}[!a.isPaused()], false)
	add("Stopped", "থামানো", !system.IsStopped(),
		map[bool]string{true: "running", false: "stopped — press Resume"}[!system.IsStopped()],
		map[bool]string{true: "চলছে", false: "থামানো — Resume চাপুন"}[!system.IsStopped()], false)

	// Regression invariants: config mirrors and selector truth must
	// hold, or a past bug has crept back in.
	regressOK := modeOK && safetyOK && (cfg.GuideMode == (cfg.ControlMode == "guide")) && sel != ""
	regressDetail := "guide mirror, control/safety values, brain selection consistent"
	regressDetailBN := "গাইড মিরর, কন্ট্রোল/সেফটি মান, ব্রেন সিলেকশন ঠিক আছে"
	if !regressOK {
		regressDetail = "invariant broken: guideMode/controlMode/safety/brainSelection inconsistent"
		regressDetailBN = "নিয়ম ভেঙেছে: guideMode/controlMode/safety/brainSelection মিলছে না"
	}
	add("Regression invariants", "রিগ্রেশন নিয়ম", regressOK, regressDetail, regressDetailBN, false)

	allOK := true
	for _, c := range checks {
		if !c.OK && !c.Optional {
			allOK = false
		}
	}
	return map[string]any{"ok": allOK, "checks": checks, "platform": runtime.GOOS,
		"sharePreview": preview, "paused": a.isPaused()}
}

// --- Subscription CLI brains (Anil idea, safe version) ---
// Fixed binary, no shell, isolated temp cwd, tools disabled /
// read-only sandbox, prompt on stdin, output capped and redacted,
// allowlisted environment (no tokens/keys/shell secrets can leak
// into the child or its logs). The CLI only PLANS (JSON steps);
// Orbital validates + executes with approvals.

func cliBrainAvailable(id string) bool {
	name := map[string]string{"codex-cli": "codex", "claude-cli": "claude"}[id]
	if name == "" {
		return false
	}
	_, err := exec.LookPath(name)
	return err == nil
}

// cliEnvAllowlist: only variables the CLI needs to find itself, its
// subscription sign-in files and the OS. Everything else — API
// keys, tokens, cloud credentials, shell history/session vars,
// credentialed proxies — is stripped, so nothing secret can leak
// into the child environment, its logs, or a plan it returns.
var cliEnvAllowlist = map[string]bool{
	"PATH": true, "HOME": true, "USER": true, "LOGNAME": true,
	"USERPROFILE": true, "APPDATA": true, "LOCALAPPDATA": true,
	"PROGRAMDATA": true, "PROGRAMFILES": true, "PROGRAMFILES(X86)": true,
	"SYSTEMROOT": true, "WINDIR": true, "COMSPEC": true, "PATHEXT": true,
	"TEMP": true, "TMP": true, "TMPDIR": true,
	"LANG": true, "LC_ALL": true, "LC_CTYPE": true, "TERM": true,
	"SHELL": true, "OS": true, "NUMBER_OF_PROCESSORS": true,
	"PROCESSOR_ARCHITECTURE": true,
	"XDG_CONFIG_HOME":        true, "XDG_DATA_HOME": true, "XDG_CACHE_HOME": true,
	"CODEX_HOME": true, "CLAUDE_CONFIG_DIR": true, // sign-in locations (paths, not secrets)
	"NO_PROXY": true, "no_proxy": true,
}

func cliEnv(environ []string) []string {
	env := []string{}
	for _, kv := range environ {
		k, v, found := strings.Cut(kv, "=")
		if !found {
			continue
		}
		if cliEnvAllowlist[k] || cliEnvAllowlist[strings.ToUpper(k)] {
			env = append(env, kv)
			continue
		}
		// Uncredentialed proxy only: a proxy URL with userinfo is a
		// secret and is stripped like everything else.
		if (k == "HTTP_PROXY" || k == "HTTPS_PROXY" || k == "http_proxy" || k == "https_proxy") &&
			!strings.Contains(v, "@") {
			env = append(env, kv)
		}
	}
	return env
}

var (
	cliSecretRe = regexp.MustCompile(`(?i)authorization\s*[:=]\s*bearer\s+\S+|bearer\s+[A-Za-z0-9._\-+/=]{8,}|(api[_-]?key|access[_-]?token|refresh[_-]?token|password|passwd|secret|authorization)\s*[:=]\s*\S+|\b(sk-[A-Za-z0-9_\-]{8,}|ghp_[A-Za-z0-9]{8,}|github_pat_[A-Za-z0-9_]{8,}|xox[baprs]-[A-Za-z0-9\-]{8,}|AKIA[0-9A-Z]{16})\b`)
	cliShellRe  = regexp.MustCompile("(?i)(^|\\n)\\s*(\\$|>|#)\\s*(rm\\s+-rf|curl\\s+[^\\n]*\\|\\s*(sh|bash)|wget\\s+[^\\n]*\\|\\s*(sh|bash)|powershell\\s+-enc|cmd\\s+/c)\\b")
)

// redactCLIText strips token/secret-looking material and shell
// command lines from CLI output before it can reach a reply, a log
// or a plan label.
func redactCLIText(s string) string {
	s = security.Redact(s)
	s = cliSecretRe.ReplaceAllString(s, "[redacted]")
	s = cliShellRe.ReplaceAllString(s, "$1[redacted-shell]")
	return s
}

func (a *app) cancelCLIBrains() {
	a.cliMu.Lock()
	cancels := make([]context.CancelFunc, 0, len(a.cliCancels))
	for _, c := range a.cliCancels {
		cancels = append(cancels, c)
	}
	a.cliMu.Unlock()
	for _, c := range cancels {
		c()
	}
}

func (a *app) runCLIBrain(ctx context.Context, id, prompt string) (string, error) {
	dir, err := os.MkdirTemp("", "orbital-cli-brain-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	a.cliMu.Lock()
	if a.cliCancels == nil {
		a.cliCancels = map[uint64]context.CancelFunc{}
	}
	a.cliSeq++
	cliID := a.cliSeq
	a.cliCancels[cliID] = cancel
	a.cliMu.Unlock()
	defer func() {
		a.cliMu.Lock()
		delete(a.cliCancels, cliID)
		a.cliMu.Unlock()
	}()
	var cmd *exec.Cmd
	switch id {
	case "codex-cli":
		cmd = exec.CommandContext(ctx, "codex", "exec", "--sandbox", "read-only",
			"--skip-git-repo-check", "--ephemeral", "-")
	case "claude-cli":
		cmd = exec.CommandContext(ctx, "claude", "-p", "--tools", "",
			"--strict-mcp-config", "--no-session-persistence", "--max-turns", "1")
	default:
		return "", fmt.Errorf("unknown cli brain")
	}
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(prompt)
	cmd.Env = cliEnv(os.Environ())
	// Kill the whole tree on cancel/timeout (Wait/brain-switch/Stop),
	// and never hang on pipes a grandchild keeps open.
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		if runtime.GOOS == "windows" {
			kill := exec.Command("taskkill", "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F")
			kill.Stdout, kill.Stderr = nil, nil
			if err := kill.Run(); err == nil {
				return nil
			}
		}
		return cmd.Process.Kill()
	}
	cmd.WaitDelay = 2 * time.Second
	var out bytes.Buffer
	cmd.Stdout = &limitedWriter{buf: &out, max: 65536}
	// Stderr is capped and discarded: CLI logs may contain paths,
	// session ids or token fragments and must never reach replies.
	cmd.Stderr = &limitedWriter{buf: &bytes.Buffer{}, max: 4096}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("cli exited: %w", err)
	}
	return redactCLIText(out.String()), nil
}

type limitedWriter struct {
	buf *bytes.Buffer
	max int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if w.buf.Len() < w.max {
		room := w.max - w.buf.Len()
		if len(p) > room {
			w.buf.Write(p[:room])
		} else {
			w.buf.Write(p)
		}
	}
	return len(p), nil
}

func (a *app) cliBrainReply(ctx context.Context, id, text string, cfg config.Config) brain.Response {
	lang := brain.DetectLanguage(text, cfg.Language)
	name := map[string]string{"codex-cli": "ChatGPT (Codex)", "claude-cli": "Claude Code"}[id]
	if !cliBrainAvailable(id) {
		return respText(lang, name+" CLI is not installed on this laptop. Install it and sign in, then select it again.",
			name+" CLI এই ল্যাপটপে ইনস্টল নেই। ইনস্টল করে সাইন ইন করুন, তারপর আবার সিলেক্ট করুন।")
	}
	prompt := "You are the planning brain for Orbital Agent, a laptop-control app. " +
		"Reply with ONLY JSON: {\"reply\":\"short answer in the user's language\",\"steps\":[{\"action\":\"open\",\"target\":\"browser\",\"label\":\"Open browser\"}]}. " +
		"steps empty for questions/chat. Allowed actions: open, close_app, type, hotkey, scroll, media, screenshot, stats, windows, window, clipboard, lock, click_at, wait. " +
		"click_at target is screen fraction x,y like 0.50,0.50 and label must name the control. " +
		"Never plan payment, credentials, shell commands, or deleting files. Never include tokens, keys, passwords or shell commands in your reply. Do exactly what was asked, nothing extra.\nUser: " + text
	raw, err := a.runCLIBrain(ctx, id, prompt)
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return respText(lang, "Paused/stopped — the CLI brain was cancelled and nothing ran.",
				"থামানো হয়েছে — CLI ব্রেন বাতিল হয়েছে, কিছু চলেনি।")
		}
		// Error text is redacted and carries no stderr/log content.
		return respText(lang, name+" did not answer ("+redactCLIText(err.Error())+"). Check its sign-in, or select another brain. I did not run it locally.",
			name+" উত্তর দেয়নি। সাইন ইন পরীক্ষা করুন বা অন্য ব্রেন সিলেক্ট করুন। লোকাল ব্রেন দিয়ে করিনি।")
	}
	plan, isJSON := parseProviderPlan(raw)
	reply := strings.TrimSpace(raw)
	var steps []brain.PlanStep
	if isJSON {
		if plan.Reply != "" {
			reply = redactCLIText(plan.Reply)
		}
		steps = stepsFromPlan(plan, text)
		for i := range steps {
			steps[i].Label = redactCLIText(steps[i].Label)
			steps[i].LabelBN = redactCLIText(steps[i].LabelBN)
		}
	}
	if brain.NegatedActionCommand(text) || (brain.IsQuestionForm(text) && !brain.IsExplicitImperative(text)) {
		steps = nil
	}
	if len(steps) == 0 {
		r := respText(lang, reply, reply)
		r.Engine, r.Provider = "cli-brain", id
		return r
	}
	if ctx != nil && ctx.Err() != nil {
		return respText(lang, "Paused/stopped — nothing ran.", "থামানো হয়েছে — কিছু চলেনি।")
	}
	opts := a.processOpts(a.store.Get())
	opts.ExplicitUserCommand = false
	opts.RemoteChat, opts.BrainPlan = nil, nil
	resp := a.eng.ContinuePlan(steps, lang, opts)
	resp.Engine, resp.Provider = "cli-brain", id
	if brain.AllStepsDone(resp) && reply != "" && !strings.Contains(resp.Reply, reply) {
		resp.Reply = reply + " " + resp.Reply
	}
	resp.SpeakText = resp.Reply
	return resp
}
