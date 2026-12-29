package brain

import (
	"testing"
	"time"

	"orbital-agent/internal/system"
)

// explicitClose bypasses only the tier/Safe rule — never
// Ask-every-time or DualCheck.
func TestAuditExplicitCloseAskDual(t *testing.T) {
	e := New()
	now := time.Now().Format(time.RFC3339)
	closeStep := []PlanStep{{Action: "close_app", Target: "chrome", Label: "Close chrome", LabelBN: "Close chrome", Status: "pending"}}
	resp := e.executePlan(closeStep, "en", ProcessOptions{
		SafeMode: true, ExplicitUserCommand: true, AskEveryTime: true}, now)
	if resp.PendingConfirm == nil {
		t.Fatal("explicit close must not bypass Ask-every-time")
	}
	dualStep := []PlanStep{{Action: "close_app", Target: "Delete", Label: "Close Delete", LabelBN: "Close Delete", Status: "pending"}}
	resp = e.executePlan(dualStep, "en", ProcessOptions{
		SafeMode: false, ExplicitUserCommand: true, DualCheck: true}, now)
	if resp.PendingConfirm == nil {
		t.Fatal("explicit close must not bypass DualCheck")
	}
	// Without Ask/Dual, explicit close still runs with no card.
	resp = e.executePlan([]PlanStep{{Action: "close_app", Target: "chrome", Label: "Close chrome", LabelBN: "Close chrome", Status: "pending"}},
		"en", ProcessOptions{SafeMode: true, ExplicitUserCommand: true}, now)
	if resp.PendingConfirm != nil {
		t.Fatal("explicit close without Ask/Dual must not ask")
	}
}

// Fallback steps pass Ask/Dual too: a risky fallback becomes the
// pending approval instead of running or being dropped.
func TestAuditFallbackAskDual(t *testing.T) {
	e := New()
	now := time.Now().Format(time.RFC3339)
	steps := []PlanStep{{
		Action: "window", Target: "focus NoSuchWindowXYZ", Label: "Focus window", LabelBN: "Focus window", Status: "pending",
		Fallbacks: [][]PlanStep{{{Action: "hotkey", Target: "shift+delete", Label: "Press SHIFT+DELETE", LabelBN: "Press DELETE", Status: "pending"}}},
	}}
	resp := e.executePlan(steps, "en", ProcessOptions{SafeMode: false, DualCheck: true}, now)
	if resp.PendingConfirm == nil || resp.PendingConfirm.Action != "hotkey" {
		t.Fatalf("risky fallback must become pending approval: %+v", resp.PendingConfirm)
	}
}

// ExecuteStepChecked re-checks read-only/guide/stop and validity
// at dispatch, after approval creation.
func TestAuditExecuteStepCheckedModes(t *testing.T) {
	e := New()
	step := PlanStep{Action: "open", Target: "notepad", Label: "Open notepad", Status: "pending"}
	if res := e.ExecuteStepChecked(step, "en", ProcessOptions{ReadOnlyMode: true}); res.OK {
		t.Fatal("readonly ExecuteStep must refuse mutating step")
	}
	if res := e.ExecuteStepChecked(step, "en", ProcessOptions{GuideMode: true}); res.OK {
		t.Fatal("guide ExecuteStep must refuse mutating step")
	}
	if res := e.ExecuteStepChecked(PlanStep{Action: "hotkey", Target: "win+foo+r"}, "en", ProcessOptions{}); res.OK {
		t.Fatal("invalid hotkey must refuse")
	}
	if res := e.ExecuteStepChecked(PlanStep{Action: "stats"}, "en", ProcessOptions{ReadOnlyMode: true}); !res.OK {
		t.Fatal("readonly stats must run")
	}
}

// DualCheck is blind: it sees target + target-lock identity, never
// the planner label. Unidentified clicks disagree; a locked benign
// control with a scary label does not; tier2 risky targets do.
func TestAuditDualCheckBlind(t *testing.T) {
	unidentified := PlanStep{Action: "click_at", Target: "0.5,0.5", Label: "Click Play"}
	if DualCheckStep(unidentified, 1) == "" {
		t.Fatal("unidentified click must disagree under dual-check")
	}
	locked := PlanStep{Action: "click_at", Target: "0.5,0.5", Label: "Click Delete",
		Fingerprint: "abc", LockName: "Play", LockType: "Button"}
	if reason := DualCheckStep(locked, 1); reason != "" {
		t.Fatalf("blind verifier must ignore planner label, got %q", reason)
	}
	riskyLocked := PlanStep{Action: "click_at", Target: "0.5,0.5", Label: "Click Play",
		Fingerprint: "abc", LockName: "Delete file", LockType: "Button"}
	if DualCheckStep(riskyLocked, 2) == "" {
		t.Fatal("risky locked control at tier2 must disagree")
	}
	if DualCheckStep(PlanStep{Action: "open", Target: "delete-tool"}, 2) == "" {
		t.Fatal("tier2 risky open must disagree")
	}
	if DualCheckStep(PlanStep{Action: "open", Target: "notepad", RequiresApproval: true}, 1) == "" {
		t.Fatal("flagged tier1 step must disagree")
	}
}

// Receipts carry honest uncertainty + undo/replay; unknown is not
// verified done. Grounding router prefers UIA, then vision, then ask.
func TestAuditReceiptUndoGrounding(t *testing.T) {
	e := New()
	now := time.Now().Format(time.RFC3339)
	resp := e.executePlan([]PlanStep{{Action: "type", Text: "hello", Label: "Type hello", LabelBN: "Type hello", Status: "pending"}},
		"en", ProcessOptions{SafeMode: false, OneActionReobserve: true}, now)
	if len(resp.Receipts) != 1 {
		t.Fatalf("receipts=%+v", resp.Receipts)
	}
	r := resp.Receipts[0]
	if r.Outcome != system.OutcomeUnknown || r.Verified {
		t.Fatalf("type receipt must be unknown/unverified: %+v", r)
	}
	if !r.Reversible || r.Undo == nil || r.Undo.Target != "ctrl+z" || r.Replay == nil {
		t.Fatalf("receipt undo/replay missing: %+v", r)
	}
	if !r.Reobserved {
		t.Fatal("one-action-re-observe must re-observe after mutating step")
	}
	if AllStepsDone(resp) {
		t.Fatal("unknown outcome must not count as verified done")
	}
	click := PlanStep{Action: "click_at", Target: "0.5,0.5"}
	if GroundingRoute(click, true, true) != "uia" ||
		GroundingRoute(click, false, true) != "vision" ||
		GroundingRoute(click, false, false) != "ask" {
		t.Fatal("grounding router must be UIA > vision > ask")
	}
	if _, ok := UndoStepFor(PlanStep{Action: "shell", Target: "dir"}); ok {
		t.Fatal("shell must not claim reversible")
	}
	undo, ok := UndoStepFor(PlanStep{Action: "open", Target: "notepad"})
	if !ok || undo.Action != "close_app" {
		t.Fatalf("open undo=%+v ok=%v", undo, ok)
	}
}
