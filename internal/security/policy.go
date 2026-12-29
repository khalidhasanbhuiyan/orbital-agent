package security

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
)

// ApprovalPolicy is the single approval rule every surface (local
// brain plans, Muse MCP, fast commands, file actions, main.go
// approveOrRun) must apply, so Ask-every-time and DualCheck cannot
// be bypassed by choosing a different surface (security audit).
type ApprovalPolicy struct {
	SafeMode     bool // tier>=2 / flagged steps ask
	AskEveryTime bool // every mutating step asks, Safe Mode or not
	DualCheck    bool // second verifier; disagreement asks
}

// IsReadOnlyAction reports actions that only observe. Screenshot is
// deliberately NOT read-only: it captures the screen and writes a
// file, so Ask-every-time gates it.
func IsReadOnlyAction(action string) bool {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "stats", "windows", "view_screen":
		return true
	}
	return false
}

// NeedsApproval applies the full policy. readOnly steps never ask
// (they cannot mutate); every other step asks when AskEveryTime is
// on, when DualCheck disagrees, or when the Safe Mode / tier /
// hard-floor rule (NeedsApprovalFor) says so.
func (p ApprovalPolicy) NeedsApproval(action, target string, tier int, flagged, readOnly bool) bool {
	if readOnly || IsReadOnlyAction(action) {
		return false
	}
	// Ordinary Tier-1 click/type/open/hotkey/scroll NEVER asks, in
	// any mode (user rule v7.28.3). Ask-every-time and DualCheck
	// only gate Tier>=2 / genuinely risky steps.
	if !p.SafeMode {
		// Safe OFF: Ask-every-time/DualCheck do not create cards;
		// only the floor/destructive rule in NeedsApprovalFor does.
		return NeedsApprovalFor(action, target, tier, flagged, false)
	}
	if tier < 2 && !flagged {
		return NeedsApprovalFor(action, target, tier, flagged, p.SafeMode)
	}
	if p.AskEveryTime {
		return true
	}
	if p.DualCheck && DualCheckReason(action, target, tier, flagged) != "" {
		return true
	}
	return NeedsApprovalFor(action, target, tier, flagged, p.SafeMode)
}

var dualRiskyRe = regexp.MustCompile(`(?i)\b(delete|remove|erase|format|pay|payment|checkout|buy|transfer|bank|send|submit|publish|post|install|uninstall|shutdown|restart|password|passcode|credential|credentials|otp|sign in|log in|card number|cvv)\b|মুছে|ডিলিট|পেমেন্ট|পাসওয়ার্ড|পাঠাও|পাঠান|ইনস্টল`)

// RiskyText reports whether free text (a model label, a control
// name, a window title) names a destructive/sending/payment action.
func RiskyText(text string) bool {
	return dualRiskyRe.MatchString(text) || riskyTargetRe.MatchString(text)
}

// DualCheckReason is the deterministic second verifier shared by
// brain plans, MCP and fast commands: it independently
// re-classifies the action and flags any disagreement with the
// caller's tier, a risky word below Tier 3 (Tier 2 risky steps
// previously passed silently), or a planner-flagged step classified
// as ordinary Tier 1. Returns "" when both checks agree.
func DualCheckReason(action, target string, tier int, flagged bool) string {
	if derived, _ := Classify(action, target); derived > tier {
		return "re-classified at a higher tier"
	}
	if tier < 3 && RiskyText(target) {
		return "risky action below tier 3"
	}
	if flagged && tier < 2 {
		return "flagged risky but classified ordinary"
	}
	return ""
}

// knownApprovalActions are actions Classify can describe
// canonically from action+target alone.
var knownApprovalActions = map[string]bool{
	"media": true, "scroll": true, "stats": true, "windows": true,
	"view_screen": true, "muse": true, "screenshot": true,
	"close_app": true, "click": true, "click_at": true, "type": true,
	"open": true, "hotkey": true, "window": true, "clipboard": true,
	"shell": true, "run_command": true, "lock": true,
	"delete_file": true, "delete_workflow": true, "save_workflow": true,
}

// CanonicalDescription builds the approval-card description from the
// actual action+target, never from a model-supplied label alone: a
// benign label ("Open notes") can no longer hide a shell command, a
// risky click or a startup-folder open. The label is kept only as a
// clearly-marked suffix when it adds information. Unknown/install
// actions (no canonical form; e.g. the Orbital update card, whose
// text is app-generated, not model-generated) keep their label.
func CanonicalDescription(action, target, label string) string {
	action = strings.ToLower(strings.TrimSpace(action))
	label = strings.TrimSpace(label)
	viaMuse := strings.HasSuffix(label, " (via Muse)")
	label = strings.TrimSpace(strings.TrimSuffix(label, " (via Muse)"))
	if !knownApprovalActions[action] {
		if label != "" {
			return withViaMuse(truncate(Redact(label), 240), viaMuse)
		}
		return withViaMuse(truncate(Redact(strings.TrimSpace(action+" "+target)), 240), viaMuse)
	}
	effective := target
	if action == "click" || action == "click_at" {
		// The label names the control; coordinates alone hide it.
		effective = strings.TrimSpace(label + " " + target)
	} else if strings.TrimSpace(effective) == "" {
		effective = label
	}
	_, desc := Classify(action, effective)
	switch action {
	case "delete_file":
		desc = "Delete file: " + truncate(Redact(target), 80)
	case "delete_workflow":
		desc = "Delete workflow: " + truncate(Redact(target), 80)
	case "save_workflow":
		desc = "Save workflow: " + truncate(Redact(target), 80)
	case "screenshot":
		desc = "Take screenshot (saves an image of the screen)"
	case "scroll":
		desc = "Scroll " + truncate(Redact(target), 40)
	case "media":
		desc = "Media key: " + truncate(Redact(target), 40)
	}
	if label != "" && !strings.Contains(desc, label) && !strings.Contains(label, desc) {
		desc += " — requested as: " + truncate(Redact(label), 100)
	}
	return withViaMuse(truncate(desc, 240), viaMuse)
}

func withViaMuse(desc string, viaMuse bool) string {
	if viaMuse && !strings.HasSuffix(desc, " (via Muse)") {
		return desc + " (via Muse)"
	}
	return desc
}

// DispatchGate is the single dispatch/OS-layer gate: every surface
// that can cause an OS action (brain plans, approved-step execution,
// MCP, fast commands, file actions, and main.go dispatch) checks
// the same gate, so read-only/guide/stop cannot be bypassed by
// entering through a surface that forgot a mode check. Read-only
// and guide block mutating actions outright — approval cannot
// override them; only switching mode can.
type DispatchGate struct {
	Stopped      bool
	GuideMode    bool
	ReadOnlyMode bool
	Policy       ApprovalPolicy
}

const (
	DecisionAllow    = "allow"
	DecisionApproval = "approval"
	DecisionBlocked  = "blocked"
)

// Check returns (decision, reason) for one action.
func (g DispatchGate) Check(action, target string, tier int, flagged bool) (string, string) {
	readOnly := IsReadOnlyAction(action)
	if g.Stopped {
		return DecisionBlocked, "stopped by user"
	}
	if g.ReadOnlyMode && !readOnly {
		return DecisionBlocked, "read-only mode: mutating action blocked at dispatch"
	}
	if g.GuideMode && !readOnly {
		return DecisionBlocked, "guide mode: showing only, action not executed"
	}
	if g.Policy.NeedsApproval(action, target, tier, flagged, readOnly) {
		return DecisionApproval, "approval required by policy"
	}
	return DecisionAllow, ""
}

// TargetFingerprint is the Target Lock identity of a grounded
// target: a hash of the independently observed element identity
// (name/type/bounds/context), never of the planner's label. The
// click path re-resolves the element and recomputes this before
// clicking; a mismatch means the screen changed and no click fires.
func TargetFingerprint(name, controlType string, x, y, w, h int, context string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(name)) + "|" +
		strings.ToLower(strings.TrimSpace(controlType)) + "|" +
		itoa(x) + "," + itoa(y) + "," + itoa(w) + "," + itoa(h) + "|" +
		strings.ToLower(strings.TrimSpace(context))))
	return hex.EncodeToString(sum[:8])
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [12]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
