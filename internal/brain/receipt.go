package brain

import (
	"fmt"
	"strings"

	"orbital-agent/internal/security"
	"orbital-agent/internal/system"
)

// ActionReceipt is the per-action record (Arena P0 Target Lock +
// Action Receipt): what was targeted (fingerprint/grounding), what
// tier it ran at, the honest uncertainty state
// (succeeded|failed|unknown), whether it can be undone and how,
// and the exact step to replay. A receipt with Outcome "unknown"
// was dispatched but not verified — never report it as done.
type ActionReceipt struct {
	Index        int       `json:"index"`
	Action       string    `json:"action"`
	Target       string    `json:"target,omitempty"` // redacted
	Tier         int       `json:"tier"`
	Outcome      string    `json:"outcome"` // succeeded|failed|unknown
	Verified     bool      `json:"verified"`
	Reobserved   bool      `json:"reobserved,omitempty"`
	Reversible   bool      `json:"reversible"`
	Undo         *PlanStep `json:"undo,omitempty"`
	Replay       *PlanStep `json:"replay,omitempty"`
	Fingerprint  string    `json:"fingerprint,omitempty"`
	Grounding    string    `json:"grounding,omitempty"` // uia|vision|ask|direct
	ActiveWindow string    `json:"activeWindow,omitempty"`
	Message      string    `json:"message,omitempty"`
}

// ReceiptFor builds a receipt from an executed step and its result.
func ReceiptFor(step PlanStep, res system.ActionResult) ActionReceipt {
	outcome := res.FinalizeOutcome().Outcome
	undo, reversible := UndoStepFor(step)
	replay := step
	replay.Status = "pending"
	replay.Outcome = ""
	target := stepTargetText(step)
	if step.Action == "click" || step.Action == "click_at" {
		target = step.Target
		if step.LockName != "" {
			target = step.LockName + " @ " + step.Target
		}
	}
	return ActionReceipt{
		Index: step.Index, Action: step.Action,
		Target: security.Redact(target), Tier: StepTier(step),
		Outcome: outcome, Verified: outcome == system.OutcomeSucceeded,
		Reversible: reversible, Undo: undo, Replay: &replay,
		Fingerprint: step.Fingerprint, Grounding: groundingOf(step),
		Message: res.Message,
	}
}

func groundingOf(step PlanStep) string {
	if step.Grounding != "" {
		return step.Grounding
	}
	if step.Action == "click" || step.Action == "click_at" {
		if step.Fingerprint != "" {
			return "uia"
		}
		return "ask"
	}
	return "direct"
}

// GroundingRoute is the Grounding Router (Arena P0): UIA element
// identity first, vision checkpoint second, ask the user last.
// Clicks are the only steps that need grounding; everything else
// is direct.
func GroundingRoute(step PlanStep, uiaAvailable, visionAvailable bool) string {
	if step.Action != "click" && step.Action != "click_at" {
		return "direct"
	}
	if step.Fingerprint != "" || uiaAvailable {
		return "uia"
	}
	if visionAvailable {
		return "vision"
	}
	return "ask"
}

// LockStepToElement applies a Target Lock from an independently
// observed UIA element: identity + bounds + fingerprint. The click
// path re-resolves this element before clicking (runStep).
func LockStepToElement(step *PlanStep, el system.UIElement, context string) {
	step.LockName = el.Name
	step.LockType = el.ControlType
	step.LockX, step.LockY, step.LockW, step.LockH = el.X, el.Y, el.W, el.H
	step.Grounding = "uia"
	step.Fingerprint = security.TargetFingerprint(el.Name, el.ControlType, el.X, el.Y, el.W, el.H, context)
}

// UndoStepFor returns the undo step and whether the action is
// reversible at all. Shell, lock, send/submit-type clicks, Enter
// and clipboard replacement are not reversible and say so.
func UndoStepFor(step PlanStep) (*PlanStep, bool) {
	mk := func(action, target, label string) *PlanStep {
		return &PlanStep{Action: action, Target: target, Label: label, LabelBN: label, Status: "pending"}
	}
	switch step.Action {
	case "open":
		low := strings.ToLower(strings.TrimSpace(step.Target))
		if strings.Contains(low, "://") || strings.ContainsAny(low, `\/:`) {
			return nil, false
		}
		return mk("close_app", step.Target, "Undo: close "+step.Target), true
	case "close_app":
		return mk("open", step.Target, "Undo: reopen "+step.Target), true
	case "window":
		low := strings.ToLower(strings.TrimSpace(step.Target))
		switch {
		case strings.HasPrefix(low, "close "):
			return mk("open", strings.TrimSpace(step.Target[6:]), "Undo: reopen"), true
		case low == "minimize" || strings.HasPrefix(low, "minimize "):
			return mk("window", "restore "+strings.TrimSpace(strings.TrimPrefix(low, "minimize")), "Undo: restore window"), true
		case low == "maximize" || strings.HasPrefix(low, "maximize "):
			return mk("window", "restore "+strings.TrimSpace(strings.TrimPrefix(low, "maximize")), "Undo: restore window"), true
		}
		return nil, false
	case "type":
		return mk("hotkey", "ctrl+z", "Undo typing (Ctrl+Z)"), true
	case "hotkey":
		_, canon, err := security.ParseHotkey(step.Target)
		if err != nil {
			return nil, false
		}
		switch canon {
		case "ctrl+z":
			return mk("hotkey", "ctrl+y", "Redo (Ctrl+Y)"), true
		case "ctrl+y":
			return mk("hotkey", "ctrl+z", "Undo (Ctrl+Z)"), true
		case "ctrl+x":
			return mk("hotkey", "ctrl+v", "Undo cut (Ctrl+V)"), true
		case "delete", "backspace", "ctrl+delete", "ctrl+backspace":
			return mk("hotkey", "ctrl+z", "Undo delete (Ctrl+Z)"), true
		}
		return nil, false
	case "scroll":
		if step.Target == "up" {
			return mk("scroll", "down", "Undo: scroll down"), true
		}
		return mk("scroll", "up", "Undo: scroll up"), true
	case "media":
		switch step.Target {
		case "vol_up":
			return mk("media", "vol_down", "Undo: volume down"), true
		case "vol_down":
			return mk("media", "vol_up", "Undo: volume up"), true
		case "mute", "play_pause":
			return mk("media", step.Target, "Undo: toggle again"), true
		}
		return nil, false
	}
	return nil, false
}

// ReversibleStep reports whether a step can be undone.
func ReversibleStep(step PlanStep) bool {
	_, ok := UndoStepFor(step)
	return ok
}

// UndoReceipt executes a receipt's undo step through the same
// dispatch gate as any action (read-only/guide/stop block it;
// Ask/Dual/tier may require approval, reported as needsApproval
// instead of running). After undoing it re-observes the screen
// state and verifies what it can; the returned receipt carries
// the honest outcome.
func (e *Engine) UndoReceipt(receipt ActionReceipt, lang string, opts ProcessOptions) (ActionReceipt, bool) {
	if receipt.Undo == nil || !receipt.Reversible {
		return ActionReceipt{Action: receipt.Action, Outcome: system.OutcomeFailed,
			Message: "This action cannot be undone."}, false
	}
	undo := *receipt.Undo
	tier := StepTier(undo)
	gate := DispatchGateFor(opts, e.isStopped() || system.IsStopped())
	decision, reason := gate.Check(undo.Action, stepTargetText(undo), tier, undo.RequiresApproval)
	if decision == security.DecisionBlocked {
		return ActionReceipt{Action: undo.Action, Tier: tier, Outcome: system.OutcomeFailed,
			Message: "Undo blocked: " + reason}, false
	}
	if decision == security.DecisionApproval {
		return ActionReceipt{Action: undo.Action, Tier: tier, Outcome: system.OutcomeUnknown,
			Message: "Undo needs approval first."}, true
	}
	res := e.ExecuteStepChecked(undo, lang, opts)
	out := ReceiptFor(undo, res)
	out.Reobserved = true
	out.ActiveWindow = system.SafeStats().ActiveWindow
	out.Verified = VerifyReceipt(out)
	return out, false
}

// VerifyReceipt: only a succeeded outcome with a re-observation
// (or a verified-by-construction action) counts as verified.
// Unknown stays unknown until re-observed state confirms it.
func VerifyReceipt(r ActionReceipt) bool {
	if r.Outcome != system.OutcomeSucceeded {
		return false
	}
	return r.Verified || r.Reobserved
}

// DispatchGateFor builds the single dispatch gate from process
// options, for brain/MCP/fastcmd/file/main dispatch surfaces.
func DispatchGateFor(opts ProcessOptions, stopped bool) security.DispatchGate {
	return security.DispatchGate{
		Stopped: stopped, GuideMode: opts.GuideMode,
		ReadOnlyMode: opts.ReadOnlyMode,
		Policy: security.ApprovalPolicy{
			SafeMode: opts.SafeMode, AskEveryTime: opts.AskEveryTime,
			DualCheck: opts.DualCheck,
		},
	}
}

// blindTargetText is what the dual-check verifier sees: the actual
// target/text only, never the planner's label (Arena P0 blind
// independent verification). A benign label cannot hide a risky
// target, and a risky label cannot condemn a benign target —
// click identity comes from the Target Lock fingerprint instead.
func blindTargetText(step PlanStep) string {
	if step.Text != "" && (step.Action == "type" || step.Action == "clipboard") {
		return step.Text
	}
	return step.Target
}

// lockClickStep grounds a click step before it is gated: UIA
// element at the point first (Target Lock), a preceding verified
// screenshot checkpoint second (vision), otherwise grounding
// "ask" — DualCheck then routes it to approval. Returns a tier
// floor from the independently observed element name.
func lockClickStep(step *PlanStep, prevScreenshot bool) int {
	if step.Action != "click" && step.Action != "click_at" {
		return 0
	}
	if step.Fingerprint != "" {
		if step.LockName != "" {
			tier, _ := security.Classify("click", step.LockName)
			return tier
		}
		return 0
	}
	var fx, fy float64
	if _, err := scanCoords(step.Target, &fx, &fy); err != nil {
		step.Grounding = "ask"
		return 0
	}
	stats := system.SafeStats()
	if els, err := system.ForegroundElements(); err == nil && stats.ScreenWidth > 0 && stats.ScreenHeight > 0 {
		px, py := int(fx*float64(stats.ScreenWidth)), int(fy*float64(stats.ScreenHeight))
		var best *system.UIElement
		for i := range els {
			el := &els[i]
			if !el.Clickable() || !el.Contains(px, py) {
				continue
			}
			if best == nil || el.W*el.H < best.W*best.H {
				best = el
			}
		}
		if best != nil {
			LockStepToElement(step, *best, stats.ActiveWindow)
			tier, _ := security.Classify("click", best.Name)
			return tier
		}
	}
	if prevScreenshot {
		step.Grounding = "vision"
		step.Fingerprint = security.TargetFingerprint("vision", step.Target, 0, 0, 0, 0, stats.ActiveWindow)
		return 0
	}
	step.Grounding = "ask"
	return 0
}

func scanCoords(target string, fx, fy *float64) (int, error) {
	return fmt.Sscanf(strings.TrimSpace(target), "%f,%f", fx, fy)
}
