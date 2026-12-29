package system

import (
	"sync"
	"time"
)

// Mac permission state (v7.21): a denied permission disables ONLY
// that feature; the rest of Orbital keeps working. No repeated
// nagging — state is shown in Settings with an Open System
// Settings button and a Re-check button.
type PermissionState struct {
	Platform              string          `json:"platform"`
	Accessibility         bool            `json:"accessibility"`                         // click/type/hotkey
	Screen                bool            `json:"screen"`                                // Live screen capture
	Microphone            bool            `json:"microphone"`                            // voice
	AppleEvents           bool            `json:"appleEvents"`                           // app control automation
	Features              map[string]bool `json:"features"`                              // feature -> enabled
	BundlePath            string          `json:"bundlePath,omitempty"`                  // running .app path (Mac diagnostics)
	InApplications        bool            `json:"inApplications,omitempty"`              // false = TCC grants won't stick
	Signing               string          `json:"signing,omitempty"`                     // ad-hoc/unsigned/developer-id
	Warning               string          `json:"warning,omitempty"`                     // move-to-Applications guidance
	RunningPath           string          `json:"runningPath,omitempty"`                 // backend executable path
	CaptureHelper         string          `json:"captureHelper,omitempty"`               // process that actually captures
	CaptureIdentity       string          `json:"captureIdentity,omitempty"`             // signing identifier name only, NOT stable TCC identity
	CodeIdentifier        string          `json:"codeIdentifier,omitempty"`              // bundle codesign Identifier
	Signature             string          `json:"signature,omitempty"`                   // bundle Signature (adhoc/developer-id/...)
	TeamIdentifier        string          `json:"teamIdentifier,omitempty"`              // bundle TeamIdentifier (not set = ad-hoc)
	CDHash                string          `json:"cdHash,omitempty"`                      // bundle CDHash (changes per build)
	DesignatedRequirement string          `json:"designatedRequirement,omitempty"`       // DR type: cdhash/identifier-only/anchor/unknown
	HelperCDHash          string          `json:"helperCdHash,omitempty"`                // capture helper CDHash
	HelperDesignatedReq   string          `json:"helperDesignatedRequirement,omitempty"` // helper DR type
	ReapprovalMayBeNeeded bool            `json:"reapprovalMayBeNeeded,omitempty"`       // ad-hoc: TCC may re-ask after update
	HelperErrorCode       string          `json:"helperErrorCode,omitempty"`             // helper_compile_failed/preflight_failed/... (not permission)
	HelperError           string          `json:"helperError,omitempty"`                 // helper failure detail, distinct from missing permission
	ScreenKnown           bool            `json:"screenKnown"`                           // false = screen state unknown (helper failed), not "denied"
	PackagedHelperMissing bool            `json:"packagedHelperMissing,omitempty"`       // bundle has no current packaged OrbitalCapture (Linux zip); runtime helper used instead
}

// EvaluatePermissions derives per-feature enablement from raw
// permission checks. Grant-then-revoke is reflected on re-check:
// features follow the current state, nothing latches.
func EvaluatePermissions(platform string, accessibility, screen, mic, appleEvents bool) PermissionState {
	return PermissionState{
		Platform:      platform,
		Accessibility: accessibility,
		Screen:        screen,
		Microphone:    mic,
		AppleEvents:   appleEvents,
		Features: map[string]bool{
			"control": accessibility && appleEvents, // click/type/hotkey
			"live":    screen,                       // live screen view
			"voice":   mic,                          // voice input
			"chat":    true,                         // always works
			"brain":   true,                         // always works
		},
	}
}

// Permission check cache: TCC probes spawn osascript; the Apple Events
// probe can itself trigger a system prompt when not yet granted, so
// probing on every UI refresh makes macOS ask again and again.
// Cache for 5 minutes; only an explicit Re-check (force) re-probes.
// Granted state is never re-requested: probes are preflight-only
// (AXIsProcessTrusted / CGPreflightScreenCaptureAccess, no request APIs).
var (
	permMu     sync.Mutex
	permCached PermissionState
	permAt     time.Time
	permProber = probePermissions // platform impl; stubbed in tests
)

const permCacheTTL = 5 * time.Minute

func CheckPermissions() PermissionState { return checkPermissions(false) }

// CheckPermissionsForce is the Re-check button path (user click only).
func CheckPermissionsForce() PermissionState { return checkPermissions(true) }

func checkPermissions(force bool) PermissionState {
	permMu.Lock()
	defer permMu.Unlock()
	if !force && !permAt.IsZero() && time.Since(permAt) < permCacheTTL {
		return permCached
	}
	permCached = permProber()
	permAt = time.Now()
	return permCached
}
