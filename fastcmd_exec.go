package main

// v7.24.0 Opensky-inspired hybrid controlling (MIT, see NOTICE-opensky.txt):
// exact local fast commands run with no model call; UIA-first targeting
// with number labels + blue pointer + close-up recheck before click;
// workflows replay validated steps. Anything not exact falls through to
// the selected Brain unchanged. Fast path only when Orbital brain is
// selected (exclusive-brain rule: a selected connected brain acts alone).
//
// Security audit: fast commands pass the same dispatch gate as brain
// plans and MCP (security.DispatchGate) — Ask-every-time, DualCheck,
// Safe Mode, guide/read-only/stop all apply here too. Approvals are
// server-bound closures that re-check modes at execution and, inside
// a workflow, continue the remaining steps after approval.

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"orbital-agent/internal/brain"
	"orbital-agent/internal/config"
	"orbital-agent/internal/fastcmd"
	"orbital-agent/internal/security"
	"orbital-agent/internal/system"
	"orbital-agent/internal/ui"
)

// numbersTTL is the single lifetime of a numbers snapshot: the
// overlay duration, the spoken reply and the click-number expiry
// all derive from it so they can never disagree (Arena audit).
const numbersTTL = 20 * time.Second // Opensky expiry; overlay+reply+click all derive from this

var fastState struct {
	mu         sync.Mutex
	lastScroll int // signed dy of last scroll, for "a little more"
	lastAt     time.Time
	numbered   []system.NumberedElement
	numberedAt time.Time
}

func workflowStore() *fastcmd.Store {
	return fastcmd.NewStore(filepath.Join(config.ConfigDir(), "workflows"))
}

func fastReply(cfg config.Config, en, bn string, ok bool) brain.Response {
	lang := cfg.Language
	if lang != "bn" {
		lang = "en"
	}
	reply := en
	if lang == "bn" && bn != "" {
		reply = bn
	}
	status := "done"
	outcome := system.OutcomeSucceeded
	if !ok {
		status = "failed"
		outcome = system.OutcomeFailed
	}
	return brain.Response{
		Reply: reply, Language: lang, Engine: "orbital-fast",
		Steps: []brain.PlanStep{{Index: 1, Action: "fast", Label: en, LabelBN: bn, Status: status, Outcome: outcome}},
		Receipts: []brain.ActionReceipt{{Index: 1, Action: "fast", Target: security.Redact(en),
			Outcome: outcome, Verified: outcome == system.OutcomeSucceeded, Grounding: "direct"}},
		SpeakText: reply, Timestamp: time.Now().Format(time.RFC3339),
	}
}

func resultReply(cfg config.Config, r system.ActionResult) brain.Response {
	resp := fastReply(cfg, r.Message, r.MessageBN, r.OK)
	outcome := r.FinalizeOutcome().Outcome
	resp.Steps[0].Outcome = outcome
	resp.Receipts[0].Action = r.Action
	resp.Receipts[0].Outcome = outcome
	resp.Receipts[0].Verified = outcome == system.OutcomeSucceeded
	return resp
}

func fastPolicy(cfg config.Config) security.ApprovalPolicy {
	return security.ApprovalPolicy{
		SafeMode: cfg.SafeMode, AskEveryTime: cfg.SafetyLevel == "ask",
		DualCheck: cfg.DualCheck,
	}
}

func (a *app) freshCfg(cfg config.Config) config.Config {
	if a.store != nil {
		return a.store.Get()
	}
	return cfg
}

// tryFastCommand executes an exact local command. handled=false means
// the text is not an exact fast command: Brain routing continues.
func (a *app) tryFastCommand(text string, cfg config.Config) (brain.Response, bool) {
	cmd, ok := fastcmd.Parse(text)
	if !ok {
		return brain.Response{}, false
	}
	if cfg.GuideMode || cfg.ControlMode == "readonly" {
		// Guide/read-only = show only, never act.
		if a.uiMgr != nil {
			_ = a.uiMgr.Overlay(ui.OverlayCmd{Kind: ui.OverlayNote, Text: text, DurationMS: 6000})
		}
		if cfg.ControlMode == "readonly" && !cfg.GuideMode {
			return fastReply(cfg, "Read-only mode: no action taken.", "রিড-অনলি মোড: কাজ করিনি।", true), true
		}
		return fastReply(cfg, "Guide mode: showing only, no action taken.", "গাইড মোড: শুধু দেখাচ্ছি, কাজ করিনি।", true), true
	}
	return a.execFast(cmd, cfg, 0), true
}

// approvalReply is the PendingConfirm fallback (no approvals store):
// the step is executable exactly as approved. Type/clipboard text
// goes in Text, never Target (ValidateStep/ExecuteStep read Text);
// the label is the canonical description, not a model label.
func approvalReply(cfg config.Config, action, target, label string) brain.Response {
	step := brain.PlanStep{Index: 1, Action: action, RequiresApproval: true, Status: "needs_confirm"}
	if action == "type" || action == "clipboard" {
		step.Text = target
	} else {
		step.Target = target
	}
	step.Label = security.CanonicalDescription(action, target, label)
	step.LabelBN = step.Label
	resp := fastReply(cfg, "This needs your approval first.", "আগে আপনার অনুমতি লাগবে।", true)
	resp.PendingConfirm = &step
	resp.NeedsApproval = true
	resp.Description = step.Label
	return resp
}

func approvalStepReply(cfg config.Config, step brain.PlanStep) brain.Response {
	step.Index = 1
	step.RequiresApproval = true
	step.Status = "needs_confirm"
	resp := fastReply(cfg, "This needs your approval first.", "আগে আপনার অনুমতি লাগবে।", true)
	resp.PendingConfirm = &step
	resp.NeedsApproval = true
	resp.Description = step.Label
	return resp
}

// directApproval creates a server-bound approval whose closure
// re-checks stop/guide/read-only with fresh config at execution,
// then runs exactly the approved action. Falls back to a
// PendingConfirm step when no approvals store is wired.
func (a *app) directApproval(cfg config.Config, action, target, label string, tier int, step *brain.PlanStep, run func(config.Config) brain.Response) brain.Response {
	if a.approvals == nil {
		if step != nil {
			return approvalStepReply(cfg, *step)
		}
		return fastReply(cfg, "Approval system unavailable: action not executed.", "অনুমোদন ব্যবস্থা নেই: কাজ করিনি।", false)
	}
	id := a.approvals.CreateForAction(action, label, target, tier, func() (string, error) {
		fresh := a.freshCfg(cfg)
		if system.IsStopped() {
			return "Stopped by user: action not executed.", nil
		}
		if fresh.GuideMode || fresh.ControlMode == "readonly" {
			return "Guide/read-only mode is on: action not executed.", nil
		}
		resp := run(fresh)
		return resp.Reply, nil
	})
	if id == "" {
		return fastReply(cfg, "Too many approvals are waiting. Please finish those first.", "অনেক অনুমতি অপেক্ষা করছে — আগে সেগুলো শেষ করুন।", false)
	}
	desc := security.CanonicalDescription(action, target, label)
	resp := fastReply(cfg, "This needs your approval first: "+desc, "আগে আপনার অনুমতি লাগবে: "+desc, true)
	resp.NeedsApproval = true
	resp.ApprovalID = id
	resp.Description = desc
	resp.DescriptionBN = security.DescriptionBN(desc)
	if consequence, reversible, ok := a.approvals.Lookup(id); ok {
		resp.Consequence = consequence
		resp.Reversible = &reversible
	}
	return resp
}

// fastGateInfo is the gate view of one fast command.
type fastGateInfo struct {
	action  string
	target  string
	label   string
	tier    int
	flagged bool
	needs   bool
	step    *brain.PlanStep // executable PendingConfirm fallback, if any
	// captured click context for double/right click
	x, y   int
	btn    string
	dbl    bool
	locked *system.UIElement
}

func presetChord(kind fastcmd.Kind) string {
	switch kind {
	case fastcmd.KindNextTab:
		return "ctrl+tab"
	case fastcmd.KindPreviousTab:
		return "ctrl+shift+tab"
	case fastcmd.KindZoomIn:
		return "ctrl+plus"
	case fastcmd.KindZoomOut:
		return "ctrl+minus"
	case fastcmd.KindBold:
		return "ctrl+b"
	case fastcmd.KindItalic:
		return "ctrl+i"
	case fastcmd.KindUnderline:
		return "ctrl+u"
	}
	return ""
}

// elementAtCursor returns the smallest clickable UIA element under
// (x,y), the independently observed click identity.
func elementAtPoint(x, y int) *system.UIElement {
	els, err := system.ForegroundElements()
	if err != nil {
		return nil
	}
	var best *system.UIElement
	for i := range els {
		el := &els[i]
		if !el.Clickable() || !el.Contains(x, y) {
			continue
		}
		if best == nil || el.W*el.H < best.W*best.H {
			cp := *el
			best = &cp
		}
	}
	return best
}

// fastGate maps a command to its gate action/target/tier and
// whether approval is required under the full policy. Read-only
// kinds (expect/list/hide-numbers/run-workflow itself — its steps
// are gated individually) never need approval here.
func (a *app) fastGate(cmd fastcmd.Cmd, cfg config.Config) fastGateInfo {
	g := fastGateInfo{}
	switch cmd.Kind {
	case fastcmd.KindExpect, fastcmd.KindListWorkflows, fastcmd.KindHideNumbers,
		fastcmd.KindRunWorkflow, fastcmd.KindClickNumber:
		return g // read-only, or gated in its own handler
	case fastcmd.KindScroll, fastcmd.KindScrollMore:
		dir := "down"
		if cmd.Amount < 0 {
			dir = "up"
		}
		g.action, g.target, g.label = "scroll", dir, "Scroll "+dir
		g.step = &brain.PlanStep{Action: "scroll", Target: dir, Label: g.label, LabelBN: g.label}
	case fastcmd.KindOpenFolder:
		target := cmd.Arg
		if target == "home" {
			target = "explorer"
		}
		if target == "desktop" {
			target = "shell:Desktop"
		}
		g.action, g.target, g.label = "open", target, "Open "+target
		g.step = &brain.PlanStep{Action: "open", Target: target, Label: g.label, LabelBN: g.label}
	case fastcmd.KindNextTab, fastcmd.KindPreviousTab, fastcmd.KindZoomIn,
		fastcmd.KindZoomOut, fastcmd.KindBold, fastcmd.KindItalic, fastcmd.KindUnderline:
		chord := presetChord(cmd.Kind)
		g.action, g.target, g.label = "hotkey", chord, "Press "+strings.ToUpper(chord)
		g.step = &brain.PlanStep{Action: "hotkey", Target: chord, Label: g.label, LabelBN: g.label}
	case fastcmd.KindDoubleClick, fastcmd.KindRightClick:
		// Guard: a bare double/right click at the cursor can hit
		// Delete/Send or open a context menu on an unknown
		// control. Identify the element under the cursor (UIA)
		// and the foreground window; risky/sensitive context or
		// an unidentified target under DualCheck asks first.
		st := system.SafeStats()
		g.x, g.y = st.CursorX, st.CursorY
		g.btn, g.dbl = "left", cmd.Kind == fastcmd.KindDoubleClick
		verb := "Double-click"
		if cmd.Kind == fastcmd.KindRightClick {
			g.btn, verb = "right", "Right-click"
		}
		g.locked = elementAtPoint(g.x, g.y)
		title := st.ActiveWindow
		sensitive := security.BlockedTitle(strings.NewReplacer(
			"orbital agent", "", "orbitalagent", "").Replace(strings.ToLower(title)))
		g.action = "click_at"
		fx, fy := 0.5, 0.5
		if st.ScreenWidth > 0 && st.ScreenHeight > 0 {
			fx = float64(g.x) / float64(st.ScreenWidth)
			fy = float64(g.y) / float64(st.ScreenHeight)
		}
		coords := fmt.Sprintf("%.4f,%.4f", fx, fy)
		g.step = &brain.PlanStep{Action: "click_at", Target: coords, Button: g.btn, DoubleClick: g.dbl}
		if g.locked != nil {
			g.target = g.locked.Name
			g.label = verb + " " + g.locked.Name
			brain.LockStepToElement(g.step, *g.locked, title)
			if tier, _ := security.Classify("click", g.locked.Name); tier >= 3 {
				g.flagged = true
			}
		} else {
			g.target = coords
			g.label = verb + " at cursor (unidentified target)"
			g.step.Grounding = "direct" // ordinary click: zero approval any mode
		}
		if sensitive || security.RiskyText(title) {
			g.flagged = true
			g.label = verb + " in a sensitive/risky window"
		}
		g.step.Label, g.step.LabelBN = g.label, g.label
	case fastcmd.KindType:
		g.action, g.target, g.label = "type", cmd.Arg, "Type text"
		g.step = &brain.PlanStep{Action: "type", Text: cmd.Arg, Label: g.label, LabelBN: g.label}
	case fastcmd.KindPress:
		chord := strings.ReplaceAll(cmd.Arg, "primary", "ctrl")
		g.action, g.target, g.label = "hotkey", chord, "Press "+strings.ToUpper(chord)
		g.flagged = riskyChord(chord)
		g.step = &brain.PlanStep{Action: "hotkey", Target: chord, Label: g.label, LabelBN: g.label}
	case fastcmd.KindLabel:
		g.action, g.target, g.label = "overlay", cmd.Arg, "Show label: "+cmd.Arg
	case fastcmd.KindScreenshot:
		g.action, g.target, g.label = "screenshot", "", "Take screenshot"
		if security.BlockedTitle(system.SafeStats().ActiveWindow) {
			g.flagged = true
			g.label = "Take screenshot of a sensitive window"
		}
		g.step = &brain.PlanStep{Action: "screenshot", Label: g.label, LabelBN: g.label}
	case fastcmd.KindShowNumbers:
		g.action, g.target, g.label = "overlay", "numbers", "Show number labels"
	case fastcmd.KindSaveWorkflow:
		g.action, g.target, g.label = "save_workflow", cmd.Arg, "Save workflow "+cmd.Arg
	case fastcmd.KindDeleteWorkflow:
		g.action, g.target, g.label = "delete_workflow", cmd.Arg, "Delete workflow "+cmd.Arg
		g.flagged = true // destructive: always approval
	}
	if g.action == "" {
		return g
	}
	g.tier, _ = security.Classify(g.action, g.target)
	if cmd.Kind == fastcmd.KindDeleteWorkflow {
		g.tier = 3
	}
	g.needs = cfg.SafeMode && g.flagged && (g.tier >= 3 || cmd.Kind == fastcmd.KindDeleteWorkflow ||
		cmd.Kind == fastcmd.KindDoubleClick || cmd.Kind == fastcmd.KindRightClick ||
		cmd.Kind == fastcmd.KindPress || cmd.Kind == fastcmd.KindScreenshot)
	if fastPolicy(cfg).NeedsApproval(g.action, g.target, g.tier, g.flagged, false) {
		g.needs = true
	}
	return g
}

func (a *app) execFast(cmd fastcmd.Cmd, cfg config.Config, depth int) brain.Response {
	return a.execFastMode(cmd, cfg, depth, false)
}

func (a *app) execFastMode(cmd fastcmd.Cmd, cfg config.Config, depth int, approved bool) brain.Response {
	if depth == 0 {
		gr := a.actionGate().Acquire("")
		if gr.Aborted || gr.Lease == nil {
			return fastReply(cfg, "Stopped. Press Resume to continue.", "থামানো আছে। চালিয়ে যেতে আবার চালু করুন চাপুন।", false)
		}
		defer gr.Lease.Release()
	}
	if !approved {
		if g := a.fastGate(cmd, cfg); g.needs {
			// Delete-workflow for a missing workflow fails fast,
			// no pointless approval card.
			if cmd.Kind == fastcmd.KindDeleteWorkflow {
				if _, err := workflowStore().Load(cmd.Arg); err != nil {
					return fastReply(cfg, "No workflow named "+cmd.Arg+".", cmd.Arg+" নামে ওয়ার্কফ্লো নেই।", false)
				}
			}
			return a.directApproval(cfg, g.action, g.target, g.label, g.tier, g.step,
				func(fresh config.Config) brain.Response {
					return a.runApprovedFast(cmd, g, fresh)
				})
		}
	}
	return a.runFast(cmd, cfg, depth, approved)
}

// runApprovedFast executes an approved command at depth 0 (fresh
// gate lease). Double/right click uses the captured point and
// re-resolves the locked element; everything else re-enters
// execFastMode approved (exact command, no second approval).
func (a *app) runApprovedFast(cmd fastcmd.Cmd, g fastGateInfo, cfg config.Config) brain.Response {
	if cmd.Kind == fastcmd.KindDoubleClick || cmd.Kind == fastcmd.KindRightClick {
		gr := a.actionGate().Acquire("")
		if gr.Aborted || gr.Lease == nil {
			return fastReply(cfg, "Stopped. Press Resume to continue.", "থামানো আছে।", false)
		}
		defer gr.Lease.Release()
		x, y := g.x, g.y
		if g.locked != nil {
			fresh, err := system.ForegroundElements()
			el, ok := system.RecheckElementFresh(*g.locked, fresh)
			if err != nil || !ok {
				return fastReply(cfg, "The screen changed, so I did not click.", "স্ক্রিন বদলে গেছে, তাই ক্লিক করিনি।", false)
			}
			x, y = el.Center()
		}
		return resultReply(cfg, system.ClickAt(x, y, g.btn, g.dbl))
	}
	return a.execFastMode(cmd, cfg, 0, true)
}

func (a *app) runFast(cmd fastcmd.Cmd, cfg config.Config, depth int, approved bool) brain.Response {
	switch cmd.Kind {
	case fastcmd.KindScroll:
		fastState.mu.Lock()
		fastState.lastScroll, fastState.lastAt = cmd.Amount, time.Now()
		fastState.mu.Unlock()
		return resultReply(cfg, system.Scroll(-cmd.Amount))
	case fastcmd.KindScrollMore:
		fastState.mu.Lock()
		last, at := fastState.lastScroll, fastState.lastAt
		fastState.mu.Unlock()
		if last == 0 || time.Since(at) > 15*time.Second {
			return fastReply(cfg, "Scroll which way?", "কোন দিকে স্ক্রল করব?", false)
		}
		amt := cmd.Amount
		if last < 0 {
			amt = -amt
		}
		fastState.mu.Lock()
		fastState.lastScroll, fastState.lastAt = amt, time.Now()
		fastState.mu.Unlock()
		return resultReply(cfg, system.Scroll(-amt))
	case fastcmd.KindOpenFolder:
		target := cmd.Arg
		if target == "home" {
			target = "explorer"
		}
		if target == "desktop" {
			target = "shell:Desktop"
		}
		return resultReply(cfg, system.OpenTarget(target))
	case fastcmd.KindNextTab, fastcmd.KindPreviousTab, fastcmd.KindZoomIn,
		fastcmd.KindZoomOut, fastcmd.KindBold, fastcmd.KindItalic, fastcmd.KindUnderline:
		return resultReply(cfg, system.PressHotkey(presetChord(cmd.Kind)))
	case fastcmd.KindDoubleClick, fastcmd.KindRightClick:
		// Only reached unapproved when the guard identified a
		// benign target (or DualCheck is off and context is
		// benign); approved clicks go through runApprovedFast.
		g := a.fastGate(cmd, cfg)
		x, y := g.x, g.y
		if g.locked != nil {
			x, y = g.locked.Center()
		}
		return resultReply(cfg, system.ClickAt(x, y, g.btn, g.dbl))
	case fastcmd.KindType:
		if len([]rune(cmd.Arg)) > 2000 {
			return fastReply(cfg, "Text too long to type safely.", "লেখা অনেক বড়।", false)
		}
		return resultReply(cfg, system.TypeText(cmd.Arg))
	case fastcmd.KindPress:
		chord := strings.ReplaceAll(cmd.Arg, "primary", "ctrl")
		return resultReply(cfg, system.PressHotkey(chord))
	case fastcmd.KindLabel:
		st := system.SafeStats()
		if a.uiMgr == nil {
			return fastReply(cfg, "Label is not available here.", "লেবেল এখানে পাওয়া যাচ্ছে না।", false)
		}
		if err := a.uiMgr.Overlay(ui.OverlayCmd{Kind: ui.OverlayLabel, X: st.ScreenWidth / 2, Y: st.ScreenHeight / 3, Text: cmd.Arg, DurationMS: 6000}); err != nil {
			return fastReply(cfg, "Label failed.", "লেবেল ব্যর্থ হয়েছে।", false)
		}
		return fastReply(cfg, "Label shown.", "লেবেল দেখানো হয়েছে।", true)
	case fastcmd.KindScreenshot:
		path, err := system.SaveScreenshotSafe()
		if err != nil {
			return fastReply(cfg, "Screenshot failed: "+err.Error(), "স্ক্রিনশট ব্যর্থ হয়েছে।", false)
		}
		return fastReply(cfg, "Screenshot saved to "+path, "স্ক্রিনশট সংরক্ষণ করা হয়েছে: "+path, true)
	case fastcmd.KindShowNumbers:
		return a.showNumbers(cfg)
	case fastcmd.KindHideNumbers:
		if a.uiMgr != nil {
			_ = a.uiMgr.ClearOverlay()
		}
		fastState.mu.Lock()
		fastState.numbered = nil
		fastState.mu.Unlock()
		return fastReply(cfg, "Numbers hidden.", "নম্বর লুকানো হয়েছে।", true)
	case fastcmd.KindClickNumber:
		return a.clickNumber(cmd.Amount, cfg, approved)
	case fastcmd.KindExpect:
		els, err := system.ForegroundElements()
		if err != nil {
			return fastReply(cfg, "Could not read the screen controls.", "স্ক্রিনের কন্ট্রোল পড়া যায়নি।", false)
		}
		if el, found := system.FindByName(els, cmd.Arg); found {
			return fastReply(cfg, fmt.Sprintf("Found %q on screen.", el.Name), fmt.Sprintf("স্ক্রিনে %q পেয়েছি।", el.Name), true)
		}
		return fastReply(cfg, fmt.Sprintf("%q is not on screen yet.", cmd.Arg), fmt.Sprintf("%q এখনো স্ক্রিনে নেই।", cmd.Arg), false)
	case fastcmd.KindSaveWorkflow:
		if err := workflowStore().SaveCmd(cmd); err != nil {
			return fastReply(cfg, "Could not save workflow: "+err.Error(), "ওয়ার্কফ্লো সংরক্ষণ করা যায়নি।", false)
		}
		return fastReply(cfg, fmt.Sprintf("Workflow %q saved (%d steps). Say \"run workflow %s\".", cmd.Arg, len(cmd.Steps), cmd.Arg),
			fmt.Sprintf("ওয়ার্কফ্লো %q সংরক্ষণ হয়েছে।", cmd.Arg), true)
	case fastcmd.KindListWorkflows:
		names, err := workflowStore().Names()
		if err != nil || len(names) == 0 {
			return fastReply(cfg, "No workflows saved yet.", "এখনো কোনো ওয়ার্কফ্লো নেই।", true)
		}
		return fastReply(cfg, "Workflows: "+strings.Join(names, ", "), "ওয়ার্কফ্লো: "+strings.Join(names, ", "), true)
	case fastcmd.KindDeleteWorkflow:
		// Only reached after approval (fastGate always flags it),
		// or approved=true from the approval closure.
		if err := workflowStore().Delete(cmd.Arg); err != nil {
			return fastReply(cfg, "No workflow named "+cmd.Arg+".", cmd.Arg+" নামে ওয়ার্কফ্লো নেই।", false)
		}
		return fastReply(cfg, "Workflow "+cmd.Arg+" deleted.", "ওয়ার্কফ্লো মুছে ফেলা হয়েছে।", true)
	case fastcmd.KindRunWorkflow:
		if depth > 0 {
			return fastReply(cfg, "Workflows cannot run inside workflows.", "ওয়ার্কফ্লোর ভিতরে ওয়ার্কফ্লো চলবে না।", false)
		}
		wf, err := workflowStore().Load(cmd.Arg)
		if err != nil {
			return fastReply(cfg, "No workflow named "+cmd.Arg+".", cmd.Arg+" নামে ওয়ার্কফ্লো নেই।", false)
		}
		return a.runWorkflowSteps(cmd.Arg, wf.Steps, 0, cfg, nil)
	}
	return fastReply(cfg, "That fast command is not wired yet.", "এই কমান্ড এখনো চালু হয়নি।", false)
}

// workflowFail reports exactly what happened: steps done, the
// failed step and why, and the remaining steps that were NOT run.
func workflowFail(cfg config.Config, name string, done []string, failed, reason string, remaining []string) brain.Response {
	en := fmt.Sprintf("Workflow %q stopped at %q: %s", name, failed, reason)
	if len(done) > 0 {
		en += " Done before: " + strings.Join(done, "; ") + "."
	}
	if len(remaining) > 0 {
		en += " Remaining steps not run: " + strings.Join(remaining, "; ") + "."
	} else {
		en += " No remaining steps."
	}
	return fastReply(cfg, en, "ওয়ার্কফ্লো থেমে গেছে: "+failed, false)
}

func respFailed(resp brain.Response) (string, bool) {
	for _, st := range resp.Steps {
		if st.Status == "failed" || st.Status == "blocked" || st.Status == "cancelled" {
			return resp.Reply, true
		}
	}
	return "", false
}

// runWorkflowSteps runs workflow steps from idx under the caller's
// gate lease. A step needing approval pauses the workflow with a
// server-bound approval whose closure runs that step and then
// continues the remaining steps (chaining further approvals);
// failure stops the workflow and reports done/failed/remaining.
func (a *app) runWorkflowSteps(name string, steps []string, idx int, cfg config.Config, done []string) brain.Response {
	for i := idx; i < len(steps); i++ {
		stepText := steps[i]
		remaining := steps[i+1:]
		fresh := a.freshCfg(cfg)
		if system.IsStopped() {
			return workflowFail(cfg, name, done, stepText, "Stopped by user.", steps[i:])
		}
		if fresh.GuideMode || fresh.ControlMode == "readonly" {
			return workflowFail(cfg, name, done, stepText, "Guide/read-only mode is on.", steps[i:])
		}
		cfg = fresh
		if sc, ok := fastcmd.Parse(stepText); ok {
			if sc.Kind == fastcmd.KindRunWorkflow {
				return workflowFail(cfg, name, done, stepText, "Workflows cannot run inside workflows.", remaining)
			}
			if g := a.fastGate(sc, cfg); g.needs {
				if sc.Kind == fastcmd.KindDeleteWorkflow {
					if _, err := workflowStore().Load(sc.Arg); err != nil {
						return workflowFail(cfg, name, done, stepText, "No workflow named "+sc.Arg+".", remaining)
					}
				}
				doneCopy := append([]string(nil), done...)
				resp := a.directApproval(cfg, g.action, g.target, g.label, g.tier, g.step,
					func(fresh config.Config) brain.Response {
						// Fresh lease: the original workflow turn
						// ended when the approval was created.
						gr := a.actionGate().Acquire("")
						if gr.Aborted || gr.Lease == nil {
							return fastReply(fresh, "Stopped. Press Resume to continue.", "থামানো আছে।", false)
						}
						defer gr.Lease.Release()
						r := a.runApprovedFastLocked(sc, g, fresh)
						if reason, failed := respFailed(r); failed {
							return workflowFail(fresh, name, doneCopy, stepText, reason, remaining)
						}
						if r.NeedsApproval {
							r.Reply += remainingNote(remaining)
							return r
						}
						return a.runWorkflowSteps(name, steps, i+1, fresh, append(doneCopy, stepText))
					})
				if resp.NeedsApproval {
					resp.Reply += remainingNote(remaining)
					resp.SpeakText = resp.Reply
				}
				return resp
			}
			r := a.execFastMode(sc, cfg, 1, false)
			if r.NeedsApproval || r.PendingConfirm != nil {
				// e.g. click-number approval: continuation cannot
				// be attached, so say exactly what remains.
				r.Reply += remainingNote(remaining)
				r.SpeakText = r.Reply
				return r
			}
			if reason, failed := respFailed(r); failed {
				return workflowFail(cfg, name, done, stepText, reason, remaining)
			}
		} else {
			resp := a.eng.Process(stepText, a.processOpts(cfg))
			if resp.PendingConfirm != nil || resp.NeedsApproval {
				resp.Reply += remainingNote(remaining)
				resp.SpeakText = resp.Reply
				return resp
			}
			if reason, failed := respFailed(resp); failed {
				return workflowFail(cfg, name, done, stepText, reason, remaining)
			}
		}
		done = append(done, stepText)
		time.Sleep(350 * time.Millisecond)
	}
	return fastReply(cfg, fmt.Sprintf("Workflow %q done (%d steps).", name, len(done)), "ওয়ার্কফ্লো শেষ হয়েছে।", true)
}

func remainingNote(remaining []string) string {
	if len(remaining) == 0 {
		return " No remaining workflow steps after this approval."
	}
	return " Remaining workflow steps after this approval: " + strings.Join(remaining, "; ") + "."
}

// runApprovedFastLocked is runApprovedFast for a caller already
// holding the gate lease (workflow continuation).
func (a *app) runApprovedFastLocked(cmd fastcmd.Cmd, g fastGateInfo, cfg config.Config) brain.Response {
	if cmd.Kind == fastcmd.KindDoubleClick || cmd.Kind == fastcmd.KindRightClick {
		x, y := g.x, g.y
		if g.locked != nil {
			fresh, err := system.ForegroundElements()
			el, ok := system.RecheckElementFresh(*g.locked, fresh)
			if err != nil || !ok {
				return fastReply(cfg, "The screen changed, so I did not click.", "স্ক্রিন বদলে গেছে, তাই ক্লিক করিনি।", false)
			}
			x, y = el.Center()
		}
		return resultReply(cfg, system.ClickAt(x, y, g.btn, g.dbl))
	}
	return a.execFastMode(cmd, cfg, 1, true)
}

func riskyChord(chord string) bool {
	switch strings.ToLower(chord) {
	case "alt+f4", "win+l", "meta+l", "ctrl+alt+delete", "alt+delete",
		"win+r", "meta+r", "win+x", "meta+x", "ctrl+shift+esc",
		"shift+delete", "ctrl+shift+delete", "win+delete", "meta+delete",
		"delete", "backspace", "ctrl+w", "enter":
		return true
	}
	return false
}
func (a *app) showNumbers(cfg config.Config) brain.Response {
	els, err := system.ForegroundElements()
	if err != nil {
		return fastReply(cfg, "Number labels need Windows UI Automation; not available here.", "নম্বর লেবেল এই ডিভাইসে পাওয়া যাচ্ছে না।", false)
	}
	numbered := system.Numbered(els)
	if len(numbered) == 0 {
		return fastReply(cfg, "No clickable controls found in the front window. Click the app first, then say \"show numbers\".",
			"সামনের উইন্ডোতে ক্লিক করার মতো কন্ট্রোল পাইনি।", false)
	}
	items := make([]ui.OverlayItem, 0, len(numbered))
	for _, n := range numbered {
		items = append(items, ui.OverlayItem{Num: n.Num, X: n.Element.X, Y: n.Element.Y, Label: n.Element.Name})
	}
	clearNumbered := func() {
		fastState.mu.Lock()
		fastState.numbered, fastState.numberedAt = nil, time.Time{}
		fastState.mu.Unlock()
	}
	if a.uiMgr == nil {
		clearNumbered()
		return fastReply(cfg, "Number labels are not available here.", "নম্বর লেবেল এখানে পাওয়া যাচ্ছে না।", false)
	}
	if err := a.uiMgr.Overlay(ui.OverlayCmd{Kind: ui.OverlayNumbers, Items: items, DurationMS: int(numbersTTL / time.Millisecond)}); err != nil {
		clearNumbered() // a failed overlay leaves nothing clickable
		return fastReply(cfg, "Number labels failed.", "নম্বর লেবেল ব্যর্থ হয়েছে।", false)
	}
	// Snapshot is stored only after the overlay actually showed, so
	// "click N" can never resolve a number the user never saw.
	fastState.mu.Lock()
	fastState.numbered, fastState.numberedAt = numbered, time.Now()
	fastState.mu.Unlock()
	return fastReply(cfg, fmt.Sprintf("%d controls numbered. Say \"click 2\" (example) within %d seconds.", len(numbered), int(numbersTTL/time.Second)),
		fmt.Sprintf("%dটি কন্ট্রোলে নম্বর দেওয়া হয়েছে। \"click 2\" বলুন।", len(numbered)), true)
}

func (a *app) clickNumber(num int, cfg config.Config, approved bool) brain.Response {
	fastState.mu.Lock()
	numbered, at := fastState.numbered, fastState.numberedAt
	fastState.mu.Unlock()
	clearNumbered := func() {
		fastState.mu.Lock()
		fastState.numbered, fastState.numberedAt = nil, time.Time{}
		fastState.mu.Unlock()
	}
	if len(numbered) == 0 || time.Since(at) > numbersTTL {
		clearNumbered() // expired snapshot is gone, not reusable
		return fastReply(cfg, "Numbers expired. Say \"show numbers\" first.", "নম্বর শেষ হয়ে গেছে। আগে \"show numbers\" বলুন।", false)
	}
	var target *system.NumberedElement
	for i := range numbered {
		if numbered[i].Num == num {
			target = &numbered[i]
			break
		}
	}
	if target == nil {
		return fastReply(cfg, fmt.Sprintf("No control numbered %d.", num), fmt.Sprintf("%d নম্বর কন্ট্রোল নেই।", num), false)
	}
	// Close-up revalidation against a fresh enumeration (named
	// controls must match name+type+overlap); click the FRESH
	// centre, never the stale snapshot point.
	fresh, err := system.ForegroundElements()
	freshEl, ok := system.RecheckElementFresh(target.Element, fresh)
	if err != nil || !ok {
		clearNumbered()
		return fastReply(cfg, "The screen changed, so I did not click. Say \"show numbers\" again.",
			"স্ক্রিন বদলে গেছে, তাই ক্লিক করিনি। আবার \"show numbers\" বলুন।", false)
	}
	cx, cy := freshEl.Center()
	clearNumbered() // one snapshot, one click (or one approval)
	// Same gate as every surface: Ask-every-time and DualCheck
	// (blind: observed element name is the target) included.
	tier, _ := security.Classify("click", freshEl.Name)
	if !approved && fastPolicy(cfg).NeedsApproval("click", freshEl.Name, tier, false, false) {
		stats := system.SafeStats()
		fx, fy := 0.5, 0.5
		if stats.ScreenWidth > 0 && stats.ScreenHeight > 0 {
			fx = float64(cx) / float64(stats.ScreenWidth)
			fy = float64(cy) / float64(stats.ScreenHeight)
		}
		step := brain.PlanStep{Action: "click_at", Target: fmt.Sprintf("%.4f,%.4f", fx, fy),
			Label: "Click " + freshEl.Name, LabelBN: "Click " + freshEl.Name}
		brain.LockStepToElement(&step, freshEl, stats.ActiveWindow)
		locked := freshEl
		return a.directApproval(cfg, "click", freshEl.Name, "Click "+freshEl.Name, tier, &step,
			func(fresh config.Config) brain.Response {
				// Re-resolve the locked element at execution;
				// never click stale coordinates.
				gr := a.actionGate().Acquire("")
				if gr.Aborted || gr.Lease == nil {
					return fastReply(fresh, "Stopped. Press Resume to continue.", "থামানো আছে।", false)
				}
				defer gr.Lease.Release()
				els, err := system.ForegroundElements()
				el, ok := system.RecheckElementFresh(locked, els)
				if err != nil || !ok {
					return fastReply(fresh, "The screen changed, so I did not click. Say \"show numbers\" again.",
						"স্ক্রিন বদলে গেছে, তাই ক্লিক করিনি।", false)
				}
				ex, ey := el.Center()
				if a.uiMgr != nil {
					_ = a.uiMgr.Overlay(ui.OverlayCmd{Kind: ui.OverlayPointer, X: ex, Y: ey, DurationMS: 2500})
				}
				time.Sleep(250 * time.Millisecond)
				r := system.ClickAt(ex, ey, "left", false)
				if r.OK {
					return fastReply(fresh, "Clicked "+el.Name+".", el.Name+"-এ ক্লিক করেছি।", true)
				}
				return resultReply(fresh, r)
			})
	}
	if a.uiMgr != nil {
		_ = a.uiMgr.Overlay(ui.OverlayCmd{Kind: ui.OverlayPointer, X: cx, Y: cy, DurationMS: 2500})
	}
	time.Sleep(250 * time.Millisecond) // pointer visible before click
	r := system.ClickAt(cx, cy, "left", false)
	if r.OK {
		name := freshEl.Name
		if name == "" {
			name = fmt.Sprintf("control %d", num)
		}
		return fastReply(cfg, "Clicked "+name+".", name+"-এ ক্লিক করেছি।", true)
	}
	return resultReply(cfg, r)
}
