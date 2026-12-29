// Package ui is Orbital v3's Skydive-pattern native layer: a small floating
// pill/orb that docks at the top of the screen instead of occupying it, a
// click-through overlay the agent draws on (circle/arrow/note/own-pointer),
// a tray icon + global hotkey, and Esc-Esc emergency stop.
//
// This file is pure, build-tag-free logic (state machines, snapping, speed
// timings, overlay validation, guide-mode and voice decisions) so it is fully
// unit-testable on any OS. The platform Manager lives in manager_windows.go
// (real Win32, stdlib syscall only) and manager_other.go (no-op stub with the
// same API). No new dependencies.
//
// Security notes: nothing here captures the screen, reads keystrokes beyond
// the Esc double-press check in the Windows hook, or sends data anywhere.
// The overlay and pill always show in screenshots/screen share (user
// choice): no capture exclusion. Orbital's own vision capture masks the
// pill rect internally (system.CaptureSafe) to avoid feedback loops.
package ui

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Callbacks are invoked by the native layer. They are called on their own
// goroutine on Windows (never blocking the message loop / keyboard hook), so
// they must be safe for concurrent use and must not assume ordering.
type Callbacks struct {
	OnToggle       func()        // Ctrl+Shift+Space, tray left-click, tray "Show / Hide"
	OnStop         func()        // Esc-Esc double press (emergency stop)
	OnQuit         func()        // tray "Quit"
	OnSettings     func()        // tray "Settings"
	OnReset        func()        // tray "Reset position"
	OnCloseRequest func()        // v7.23.3 Alt+F4/WM_CLOSE gated: UI shows Allow/Cancel
	Language       func() string // "en" (default) or "bn" — tray labels (v5.4)
}

var (
	ErrClosed             = errors.New("ui: manager closed")
	ErrNotStarted         = errors.New("ui: manager not started")
	ErrPillWindowNotFound = errors.New("ui: pill window not found")
)

// ---------------------------------------------------------------------------
// Pill state machine
// ---------------------------------------------------------------------------

// PillState is the floating window's shape/mode.
type PillState string

const (
	PillOrb       PillState = "orb"       // collapsed orb, docked aside
	PillBar       PillState = "pill"      // pill bar
	PillAsk       PillState = "ask"       // pill bar + Ask Orbital box only (v7.1)
	PillExpanded  PillState = "expanded"  // full panel (startup state, v3.6)
	PillListening PillState = "listening" // pill bar, mic live
	PillWorking   PillState = "working"   // pill bar, agent acting
	PillBig       PillState = "big"       // v7.23 big chat window (sidebar + chat + composer)
)

// Valid reports whether s is a known pill state.
func (s PillState) Valid() bool {
	switch s {
	case PillOrb, PillBar, PillAsk, PillExpanded, PillListening, PillWorking, PillBig:
		return true
	}
	return false
}

// PillSize returns the LOGICAL (96-DPI CSS px) window size for a state.
// Physical size = ScaleLogical(size, windowDPI) — see layout.go. Unknown
// states get the orb size.
func PillSize(s PillState) (w, h int) {
	switch s {
	case PillBar, PillListening, PillWorking:
		return PillLogicalW, PillLogicalH
	case PillAsk:
		return AskLogicalW, AskLogicalH
	case PillExpanded:
		return ExpandedLogicalW, ExpandedLogicalH
	case PillBig:
		return BigLogicalW, BigLogicalH
	default: // orb + unknown
		return OrbLogicalW, OrbLogicalH
	}
}

// pillTransitions: same-state is always an allowed no-op. The one deliberate
// restriction is Orb -> Working: the agent must surface (pill/listening/
// expanded) before it starts acting, so work never begins from a hidden orb.
var pillTransitions = map[PillState]map[PillState]bool{
	PillOrb:       {PillBar: true, PillAsk: true, PillExpanded: true, PillListening: true, PillBig: true},
	PillBar:       {PillOrb: true, PillAsk: true, PillExpanded: true, PillListening: true, PillWorking: true, PillBig: true},
	PillAsk:       {PillOrb: true, PillBar: true, PillExpanded: true, PillListening: true, PillWorking: true, PillBig: true},
	PillExpanded:  {PillOrb: true, PillBar: true, PillAsk: true, PillListening: true, PillWorking: true, PillBig: true},
	PillListening: {PillOrb: true, PillBar: true, PillAsk: true, PillExpanded: true, PillWorking: true, PillBig: true},
	PillWorking:   {PillOrb: true, PillBar: true, PillAsk: true, PillExpanded: true, PillListening: true, PillBig: true},
	PillBig:       {PillOrb: true, PillBar: true, PillAsk: true, PillExpanded: true, PillListening: true, PillWorking: true},
}

// CanPillTransition reports whether from -> to is allowed (unknown states and
// Orb -> Working are not; same-state is).
func CanPillTransition(from, to PillState) bool {
	if !from.Valid() || !to.Valid() {
		return false
	}
	if from == to {
		return true
	}
	return pillTransitions[from][to]
}

// PillMachine is a concurrency-safe pill state machine.
type PillMachine struct {
	mu       sync.Mutex
	state    PillState
	surfaced PillState // last non-orb state; Toggle restores it (big stays big)
}

// NewPillMachine starts at initial (unknown initial values become PillOrb).
func NewPillMachine(initial PillState) *PillMachine {
	if !initial.Valid() {
		initial = PillOrb
	}
	return &PillMachine{state: initial, surfaced: initial}
}

func (m *PillMachine) State() PillState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

// Transition moves to `to`, rejecting unknown states and invalid transitions
// (state is left unchanged on error).
func (m *PillMachine) Transition(to PillState) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !to.Valid() {
		return fmt.Errorf("ui: unknown pill state %q", string(to))
	}
	if !CanPillTransition(m.state, to) {
		return fmt.Errorf("ui: invalid pill transition %s -> %s", m.state, to)
	}
	m.state = to
	if to != PillOrb {
		m.surfaced = to
	}
	return nil
}

// Toggle collapses any surfaced state to the orb, or expands the orb to the
// pill bar. Returns the new state.
func (m *PillMachine) Toggle() PillState {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state == PillOrb {
		m.state = m.surfaced
		if m.state == PillOrb || !m.state.Valid() {
			m.state = PillBar
		}
	} else {
		m.surfaced = m.state
		m.state = PillOrb
	}
	return m.state
}

// ---------------------------------------------------------------------------
// Esc-Esc tracker
// ---------------------------------------------------------------------------

// EscWindow is the max gap between the two Esc presses.
const EscWindow = time.Second

// EscTracker detects two Esc presses within EscWindow. While the user is
// typing (SetTyping(true), e.g. focus is in Orbital's own chat box) presses
// are ignored entirely and any pending first press is discarded, so Esc used
// to dismiss UI while typing can never pair into an emergency stop.
type EscTracker struct {
	mu     sync.Mutex
	last   time.Time
	typing bool
}

func NewEscTracker() *EscTracker { return &EscTracker{} }

func (t *EscTracker) SetTyping(typing bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.typing = typing
	if typing {
		t.last = time.Time{}
	}
}

func (t *EscTracker) Typing() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.typing
}

// Press records one Esc press at `now` and reports whether it completes a
// double-press. After a completed double-press the tracker resets, so a
// third press starts a fresh pair.
func (t *EscTracker) Press(now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.typing {
		t.last = time.Time{}
		return false
	}
	return t.pressLocked(now)
}

// PressWithTyping is Press with an explicit typing flag for callers that
// track focus themselves.
func (t *EscTracker) PressWithTyping(now time.Time, typing bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if typing {
		t.last = time.Time{}
		return false
	}
	return t.pressLocked(now)
}

func (t *EscTracker) pressLocked(now time.Time) bool {
	if !t.last.IsZero() && !now.Before(t.last) && now.Sub(t.last) <= EscWindow {
		t.last = time.Time{}
		return true
	}
	t.last = now
	return false
}

func (t *EscTracker) Reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.last = time.Time{}
}

// ---------------------------------------------------------------------------
// Snap positioning
// ---------------------------------------------------------------------------

// SnapZone is where a dragged pill docks on drag end.
type SnapZone string

const (
	SnapNone      SnapZone = "none"
	SnapTopLeft   SnapZone = "top-left"
	SnapTopCenter SnapZone = "top-center"
	SnapTopRight  SnapZone = "top-right"
)

const (
	SnapMargin    = 16  // px from screen edge when docked left/right
	SnapTop       = 12  // px from top edge when docked
	SnapThreshold = 140 // drag must end with window top within this of the top to snap
)

// SnapPosition decides the docked position when a drag ends at (x, y) for a
// winW x winH window on a screenW x screenH screen. Ending near the top
// snaps to top-left / top-center / top-right by which horizontal third the
// window centre is in; ending lower keeps the position (clamped on-screen)
// with zone SnapNone. Degenerate sizes are clamped to something sane.
func SnapPosition(screenW, screenH, winW, winH, x, y int) (nx, ny int, zone SnapZone) {
	if screenW <= 0 {
		screenW = 1920
	}
	if screenH <= 0 {
		screenH = 1080
	}
	if winW <= 0 {
		winW = 76
	}
	if winH <= 0 {
		winH = 76
	}
	maxX := screenW - winW
	if maxX < 0 {
		maxX = 0
	}
	maxY := screenH - winH
	if maxY < 0 {
		maxY = 0
	}
	if y > SnapThreshold {
		return clamp(x, 0, maxX), clamp(y, 0, maxY), SnapNone
	}
	centre := x + winW/2
	switch {
	case centre < screenW/3:
		return clamp(SnapMargin, 0, maxX), SnapTop, SnapTopLeft
	case centre > 2*screenW/3:
		return clamp(screenW-winW-SnapMargin, 0, maxX), SnapTop, SnapTopRight
	default:
		return clamp((screenW-winW)/2, 0, maxX), SnapTop, SnapTopCenter
	}
}

// DockPosition is the v7.8 default dock: tiny orb/pill/Ask hug the
// top-right corner (least screen space); the full panel centres.
func DockPosition(s PillState, screenW, winW int) (x, y int) {
	if s == PillExpanded || s == PillBig {
		return TopCenterPosition(screenW, winW)
	}
	if screenW <= 0 {
		screenW = 1920
	}
	if winW <= 0 {
		winW = 48
	}
	return clamp(screenW-winW-SnapMargin, 0, max(0, screenW-winW)), SnapTop
}

// CenterPosition is the v7.23 big-window dock: centred both axes,
// clamped on-screen (small screens: window already screen-clamped by
// PhysicalSize, so this never pushes it off-screen).
func CenterPosition(screenW, screenH, winW, winH int) (x, y int) {
	if screenW <= 0 {
		screenW = 1920
	}
	if screenH <= 0 {
		screenH = 1080
	}
	if winW <= 0 {
		winW = BigLogicalW
	}
	if winH <= 0 {
		winH = BigLogicalH
	}
	return clamp((screenW-winW)/2, 0, max(0, screenW-winW)),
		clamp((screenH-winH)/2, 0, max(0, screenH-winH))
}

// TopCenterPosition is the panel dock: horizontally centred at the top.
func TopCenterPosition(screenW, winW int) (x, y int) {
	if screenW <= 0 {
		screenW = 1920
	}
	if winW <= 0 {
		winW = 76
	}
	return clamp((screenW-winW)/2, 0, max(0, screenW-winW)), SnapTop
}

func clamp(v, lo, hi int) int {
	if hi < lo {
		hi = lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// ---------------------------------------------------------------------------
// Action speed
// ---------------------------------------------------------------------------

// ActionSpeed paces agent actions so the user can follow (and stop) them.
type ActionSpeed string

const (
	SpeedDeliberate ActionSpeed = "deliberate"
	SpeedBalanced   ActionSpeed = "balanced"
	SpeedFast       ActionSpeed = "fast"
)

func (s ActionSpeed) Valid() bool {
	switch s {
	case SpeedDeliberate, SpeedBalanced, SpeedFast:
		return true
	}
	return false
}

// ParseActionSpeed normalises a config/UI string. Unknown values fall back
// to balanced with ok=false (never to fast: a typo must not speed the agent up).
func ParseActionSpeed(s string) (speed ActionSpeed, ok bool) {
	switch ActionSpeed(strings.ToLower(strings.TrimSpace(s))) {
	case SpeedDeliberate:
		return SpeedDeliberate, true
	case SpeedBalanced:
		return SpeedBalanced, true
	case SpeedFast:
		return SpeedFast, true
	}
	return SpeedBalanced, false
}

// SpeedTiming is the concrete pacing for an ActionSpeed.
type SpeedTiming struct {
	HighlightDwellMS  int // pause on target before clicking (user sees where)
	CursorStepDelayMS int // delay between cursor-move steps
	TypingDelayMS     int // delay between typed characters
}

func (t SpeedTiming) HighlightDwell() time.Duration {
	return time.Duration(t.HighlightDwellMS) * time.Millisecond
}
func (t SpeedTiming) CursorStepDelay() time.Duration {
	return time.Duration(t.CursorStepDelayMS) * time.Millisecond
}
func (t SpeedTiming) TypingDelay() time.Duration {
	return time.Duration(t.TypingDelayMS) * time.Millisecond
}

// Timing returns the pacing for s (unknown values pace as balanced).
func (s ActionSpeed) Timing() SpeedTiming {
	switch s {
	case SpeedDeliberate:
		return SpeedTiming{HighlightDwellMS: 900, CursorStepDelayMS: 24, TypingDelayMS: 55}
	case SpeedFast:
		return SpeedTiming{HighlightDwellMS: 180, CursorStepDelayMS: 5, TypingDelayMS: 10}
	default: // balanced + unknown
		return SpeedTiming{HighlightDwellMS: 450, CursorStepDelayMS: 12, TypingDelayMS: 28}
	}
}

// TimingFor is Timing for a raw config string.
func TimingFor(s string) SpeedTiming {
	speed, _ := ParseActionSpeed(s)
	return speed.Timing()
}

// ---------------------------------------------------------------------------
// Overlay commands
// ---------------------------------------------------------------------------

// OverlayKind is what the agent draws on the click-through overlay.
type OverlayKind string

const (
	OverlayCircle  OverlayKind = "circle"  // highlight ring around (X,Y)
	OverlayArrow   OverlayKind = "arrow"   // arrow from (X2,Y2) to (X,Y)
	OverlayNote    OverlayKind = "note"    // text note near (X,Y)
	OverlayPointer OverlayKind = "pointer" // agent's own blue triangular pointer at (X,Y)
	OverlayNumbers OverlayKind = "numbers" // number badges at Items (set-of-marks, v7.24)
	OverlayLabel   OverlayKind = "label"   // compact one-line text label near (X,Y)
	OverlayClear   OverlayKind = "clear"   // erase everything
)

func (k OverlayKind) Valid() bool {
	switch k {
	case OverlayCircle, OverlayArrow, OverlayNote, OverlayPointer,
		OverlayNumbers, OverlayLabel, OverlayClear:
		return true
	}
	return false
}

// OverlayItem is one number badge for OverlayNumbers. X, Y is the badge
// anchor in screen coordinates — the badge is centred on it, so callers
// pass the element's top-left corner and the badge straddles the corner
// instead of covering the element. Label is optional text drawn beside
// the badge; leave it empty for clean numbers-only marks.
type OverlayItem struct {
	Num   int    `json:"num"`
	X     int    `json:"x"`
	Y     int    `json:"y"`
	Label string `json:"label,omitempty"`
}

// MaxOverlayItems caps OverlayNumbers badges at 20. It matches the
// UIA numbering cap (system.MaxNumberedElements) and the fastcmd
// parse cap so every shown number is resolvable and vice versa.
const MaxOverlayItems = 20

// OverlayCmd is one drawing instruction, in screen coordinates.
type OverlayCmd struct {
	Kind       OverlayKind   `json:"kind"`
	X          int           `json:"x"`                    // target point
	Y          int           `json:"y"`                    //
	X2         int           `json:"x2,omitempty"`         // arrow tail (0,0 = auto)
	Y2         int           `json:"y2,omitempty"`         //
	Radius     int           `json:"radius,omitempty"`     // circle radius (0 = default 36)
	Text       string        `json:"text,omitempty"`       // note/label text (required for those)
	DurationMS int           `json:"durationMs,omitempty"` // auto-clear after (0 = default)
	Items      []OverlayItem `json:"items,omitempty"`      // number badges (numbers only)
}

const (
	overlayDefaultRadius   = 36
	overlayMinRadius       = 8
	overlayMaxRadius       = 240
	overlayDefaultDuration = 2500
	overlayMinDuration     = 300
	overlayMaxDuration     = 10000
	overlayNumbersDuration = 20000 // number badges live 20s (Opensky expiry)
	overlayMaxTextRunes    = 200
	overlayMaxLabelRunes   = 60
	overlayMaxItemNum      = 999 // badge width bound; larger renumbers
)

// Validate normalises and clamps the command for a screenW x screenH screen
// (non-positive screen size clamps to a 10000x10000 virtual bound). Unknown
// kinds, text-less notes/labels and item-less numbers are errors;
// everything else is clamped, never trusted as-is. Numbers items are
// capped at MaxOverlayItems with coordinates clamped on-screen; valid
// unique badge numbers are preserved, any invalid/duplicate number
// renumbers the whole set 1..N so badges can never collide. Items on
// other kinds are dropped. The receiver (and its Items slice) is not
// mutated or shared with the result.
func (c OverlayCmd) Validate(screenW, screenH int) (OverlayCmd, error) {
	if screenW <= 0 {
		screenW = 10000
	}
	if screenH <= 0 {
		screenH = 10000
	}
	out := c
	out.Kind = OverlayKind(strings.ToLower(strings.TrimSpace(string(c.Kind))))
	if !out.Kind.Valid() {
		return OverlayCmd{}, fmt.Errorf("ui: unknown overlay kind %q", string(c.Kind))
	}
	if out.Kind == OverlayClear {
		return OverlayCmd{Kind: OverlayClear}, nil
	}
	out.X = clamp(out.X, 0, screenW-1)
	out.Y = clamp(out.Y, 0, screenH-1)
	out.Text = strings.TrimSpace(out.Text)
	if utf8.RuneCountInString(out.Text) > overlayMaxTextRunes {
		out.Text = string([]rune(out.Text)[:overlayMaxTextRunes])
	}
	if (out.Kind == OverlayNote || out.Kind == OverlayLabel) && out.Text == "" {
		return OverlayCmd{}, fmt.Errorf("ui: %s overlay requires text", out.Kind)
	}
	if out.Kind == OverlayNumbers {
		items, err := validateOverlayItems(c.Items, screenW, screenH)
		if err != nil {
			return OverlayCmd{}, err
		}
		out.Items = items
	} else {
		out.Items = nil
	}
	// Text is preserved for circle/arrow/pointer too (label next to the
	// highlight) instead of being silently dropped.
	if out.Radius == 0 {
		out.Radius = overlayDefaultRadius
	}
	out.Radius = clamp(out.Radius, overlayMinRadius, overlayMaxRadius)
	if out.DurationMS == 0 {
		out.DurationMS = overlayDefaultDuration
	}
	maxDur := overlayMaxDuration
	if out.Kind == OverlayNumbers {
		maxDur = overlayNumbersDuration
	}
	out.DurationMS = clamp(out.DurationMS, overlayMinDuration, maxDur)
	if out.Kind == OverlayArrow {
		if out.X2 == 0 && out.Y2 == 0 {
			out.X2, out.Y2 = out.X-90, out.Y-90
		}
		out.X2 = clamp(out.X2, 0, screenW-1)
		out.Y2 = clamp(out.Y2, 0, screenH-1)
	} else {
		out.X2, out.Y2 = 0, 0
	}
	return out, nil
}

// validateOverlayItems caps, clamps and (when needed) renumbers number
// badges. The input slice is copied, never mutated.
func validateOverlayItems(items []OverlayItem, screenW, screenH int) ([]OverlayItem, error) {
	if len(items) == 0 {
		return nil, errors.New("ui: numbers overlay requires at least one item")
	}
	if len(items) > MaxOverlayItems {
		items = items[:MaxOverlayItems]
	}
	out := make([]OverlayItem, len(items))
	seen := make(map[int]bool, len(items))
	renumber := false
	for i, item := range items {
		item.X = clamp(item.X, 0, screenW-1)
		item.Y = clamp(item.Y, 0, screenH-1)
		item.Label = strings.TrimSpace(item.Label)
		if utf8.RuneCountInString(item.Label) > overlayMaxLabelRunes {
			item.Label = string([]rune(item.Label)[:overlayMaxLabelRunes])
		}
		if item.Num <= 0 || item.Num > overlayMaxItemNum || seen[item.Num] {
			renumber = true
		}
		seen[item.Num] = true
		out[i] = item
	}
	if renumber {
		for i := range out {
			out[i].Num = i + 1
		}
	}
	return out, nil
}

// clone returns a copy whose Items slice is independent of the original,
// so a caller mutating a returned command cannot corrupt the manager's
// recorded overlay (or a paint in progress).
func (c OverlayCmd) clone() OverlayCmd {
	if c.Items != nil {
		items := make([]OverlayItem, len(c.Items))
		copy(items, c.Items)
		c.Items = items
	}
	return c
}

// ValidateOverlayCmd is the free-function form of OverlayCmd.Validate.
func ValidateOverlayCmd(c OverlayCmd, screenW, screenH int) (OverlayCmd, error) {
	return c.Validate(screenW, screenH)
}

// ---------------------------------------------------------------------------
// Guide mode decision
// ---------------------------------------------------------------------------

// ActionDecision is what the agent may do with one planned action.
type ActionDecision struct {
	ShowOverlay bool   // draw the target on the overlay (circle/pointer/note)
	Perform     bool   // actually execute (click/type/key/...)
	Reason      string // short, user-presentable
}

var knownActions = map[string]bool{
	"click": true, "double_click": true, "right_click": true,
	"move": true, "point": true, "scroll": true, "drag": true,
	"type": true, "key": true, "hotkey": true,
	"open": true, "shell": true, "close": true,
}

// DecideAction applies guide mode: in guide mode the agent only SHOWS where
// it would act (overlay) and never performs the action — no click, no
// typing, no shell. Unknown actions are never performed in either mode.
func DecideAction(guideMode bool, action string) ActionDecision {
	action = strings.ToLower(strings.TrimSpace(action))
	if !knownActions[action] {
		return ActionDecision{ShowOverlay: false, Perform: false, Reason: "unknown action"}
	}
	if guideMode {
		return ActionDecision{ShowOverlay: true, Perform: false, Reason: "guide mode: show only, no action taken"}
	}
	return ActionDecision{ShowOverlay: true, Perform: true, Reason: "normal mode"}
}

// ShouldPerform is the boolean shortcut for DecideAction(...).Perform.
func ShouldPerform(guideMode bool, action string) bool {
	return DecideAction(guideMode, action).Perform
}

// ---------------------------------------------------------------------------
// Voice state machine + endpointing
// ---------------------------------------------------------------------------

// VoiceState is the hands-free voice loop's state (Skydive pattern: speak,
// agent works, agent speaks back, mic re-opens automatically).
type VoiceState string

const (
	VoiceIdle      VoiceState = "idle"
	VoiceListening VoiceState = "listening"
	VoiceWorking   VoiceState = "working"
	VoiceSpeaking  VoiceState = "speaking"
	VoiceMuted     VoiceState = "muted"
	VoiceError     VoiceState = "error"
)

func (s VoiceState) Valid() bool {
	switch s {
	case VoiceIdle, VoiceListening, VoiceWorking, VoiceSpeaking, VoiceMuted, VoiceError:
		return true
	}
	return false
}

// IsActive reports whether the voice loop is live (mic open or agent busy).
func (s VoiceState) IsActive() bool {
	return s == VoiceListening || s == VoiceWorking || s == VoiceSpeaking
}

// VoiceEvent drives the voice machine.
type VoiceEvent string

const (
	VoiceEventStart        VoiceEvent = "start"         // idle -> listening
	VoiceEventCommandReady VoiceEvent = "command_ready" // listening -> working (endpointed)
	VoiceEventReplyReady   VoiceEvent = "reply_ready"   // working -> speaking
	VoiceEventReplyDone    VoiceEvent = "reply_done"    // speaking -> listening (auto-resume)
	VoiceEventInterrupt    VoiceEvent = "interrupt"     // working/speaking -> listening (steer/barge-in)
	VoiceEventMute         VoiceEvent = "mute"          // listening -> muted
	VoiceEventUnmute       VoiceEvent = "unmute"        // muted -> listening
	VoiceEventToggleMute   VoiceEvent = "toggle_mute"   // listening <-> muted
	VoiceEventWaveformEnd  VoiceEvent = "waveform_end"  // listening/muted -> idle (mic session ended)
	VoiceEventError        VoiceEvent = "error"         // active/muted -> error
	VoiceEventRetry        VoiceEvent = "retry"         // error -> listening
	VoiceEventStop         VoiceEvent = "stop"          // any -> idle
)

// voiceTransitions maps (state, event) -> next state. Anything absent is an
// invalid transition and is rejected with the state unchanged. Note the two
// distinct "ends": reply_done (TTS finished) auto-resumes to listening so
// the conversation continues hands-free, while waveform_end (the mic
// session/waveform itself ended with no command) returns to idle. Stop is
// the universal escape to idle, including from speaking.
var voiceTransitions = map[VoiceState]map[VoiceEvent]VoiceState{
	VoiceIdle: {
		VoiceEventStart: VoiceListening,
		VoiceEventStop:  VoiceIdle,
	},
	VoiceListening: {
		VoiceEventCommandReady: VoiceWorking,
		VoiceEventMute:         VoiceMuted,
		VoiceEventToggleMute:   VoiceMuted,
		VoiceEventWaveformEnd:  VoiceIdle,
		VoiceEventError:        VoiceError,
		VoiceEventStop:         VoiceIdle,
	},
	VoiceWorking: {
		VoiceEventReplyReady: VoiceSpeaking,
		VoiceEventInterrupt:  VoiceListening, // user steers mid-task
		VoiceEventError:      VoiceError,
		VoiceEventStop:       VoiceIdle,
	},
	VoiceSpeaking: {
		VoiceEventReplyDone: VoiceListening, // auto-resume: mic re-opens
		VoiceEventInterrupt: VoiceListening, // barge-in
		VoiceEventError:     VoiceError,
		VoiceEventStop:      VoiceIdle,
	},
	VoiceMuted: {
		VoiceEventUnmute:      VoiceListening,
		VoiceEventToggleMute:  VoiceListening,
		VoiceEventWaveformEnd: VoiceIdle,
		VoiceEventError:       VoiceError,
		VoiceEventStop:        VoiceIdle,
	},
	VoiceError: {
		VoiceEventRetry: VoiceListening,
		VoiceEventStart: VoiceListening,
		VoiceEventStop:  VoiceIdle,
	},
}

// NextVoiceState returns the state after ev in state s, and whether that
// transition exists.
func NextVoiceState(s VoiceState, ev VoiceEvent) (VoiceState, bool) {
	next, ok := voiceTransitions[s][ev]
	return next, ok
}

// VoiceMachine is a concurrency-safe voice state machine, starting idle.
type VoiceMachine struct {
	mu    sync.Mutex
	state VoiceState
}

func NewVoiceMachine() *VoiceMachine { return &VoiceMachine{state: VoiceIdle} }

func (m *VoiceMachine) State() VoiceState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

// Handle applies an event, returning the new state. Invalid events are
// rejected with an error and the state is left unchanged.
func (m *VoiceMachine) Handle(ev VoiceEvent) (VoiceState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	next, ok := NextVoiceState(m.state, ev)
	if !ok {
		return m.state, fmt.Errorf("ui: invalid voice transition %s on %s", m.state, ev)
	}
	m.state = next
	return m.state, nil
}

// CanHandle reports whether ev is valid in the current state.
func (m *VoiceMachine) CanHandle(ev VoiceEvent) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := NextVoiceState(m.state, ev)
	return ok
}

// Endpointing: a command is ready when the user has actually said something
// (enough speech) and then paused long enough (enough trailing silence).
const (
	DefaultSilenceThreshold = 700 * time.Millisecond
	DefaultMinSpeech        = 250 * time.Millisecond
)

// EndpointConfig tunes command-ready detection.
type EndpointConfig struct {
	SilenceThreshold time.Duration // trailing silence that ends a command
	MinSpeech        time.Duration // minimum speech before silence counts
}

func DefaultEndpointConfig() EndpointConfig {
	return EndpointConfig{SilenceThreshold: DefaultSilenceThreshold, MinSpeech: DefaultMinSpeech}
}

// Ready reports whether speech followed by silence forms a complete command.
// Non-positive thresholds fall back to the defaults.
func (c EndpointConfig) Ready(silence, speech time.Duration) bool {
	threshold := c.SilenceThreshold
	if threshold <= 0 {
		threshold = DefaultSilenceThreshold
	}
	minSpeech := c.MinSpeech
	if minSpeech <= 0 {
		minSpeech = DefaultMinSpeech
	}
	return speech >= minSpeech && silence >= threshold
}

// CommandReady is Ready with the default thresholds.
func CommandReady(silence, speech time.Duration) bool {
	return DefaultEndpointConfig().Ready(silence, speech)
}

// EndpointReadyMS is CommandReady in milliseconds (for JS/UI callers).
func EndpointReadyMS(silenceMS, speechMS int) bool {
	return CommandReady(time.Duration(silenceMS)*time.Millisecond,
		time.Duration(speechMS)*time.Millisecond)
}

// ---------------------------------------------------------------------------
// Voice echo gate (audit #3: Orbital must not hear itself)
// ---------------------------------------------------------------------------

// EchoCooldown is how long the mic stays gated after TTS finishes, so room
// echo / speaker tail cannot be transcribed as a new command.
const EchoCooldown = 700 * time.Millisecond

// VoiceGate tracks speaking state. The mic may only (re)open when Orbital is
// not speaking and the post-speech cooldown has passed. Interrupt while
// speaking is by orb tap (UI) — the mic is gated, so voice barge-in cannot
// be trusted to distinguish the user from Orbital's own voice.
type VoiceGate struct {
	mu           sync.Mutex
	speaking     bool
	cooldownTill time.Time
	lastSpoken   string
}

func NewVoiceGate() *VoiceGate { return &VoiceGate{} }

func (g *VoiceGate) BeginSpeak(text string) {
	g.mu.Lock()
	g.speaking = true
	g.lastSpoken = text
	g.mu.Unlock()
}

func (g *VoiceGate) EndSpeak(now time.Time) {
	g.mu.Lock()
	g.speaking = false
	g.cooldownTill = now.Add(EchoCooldown)
	g.mu.Unlock()
}

// CanListen reports whether the mic may open at `now`.
func (g *VoiceGate) CanListen(now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return !g.speaking && !now.Before(g.cooldownTill)
}

func (g *VoiceGate) Speaking() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.speaking
}

// IsEcho reports whether a transcript is (mostly) Orbital's own last spoken
// reply — a second line of defence if audio leaked into the mic anyway.
// Word-overlap based, case/punctuation-insensitive, EN + Bangla safe.
func (g *VoiceGate) IsEcho(transcript string) bool {
	g.mu.Lock()
	spoken := g.lastSpoken
	g.mu.Unlock()
	return TranscriptIsEcho(transcript, spoken)
}

func normalizeWords(s string) map[string]int {
	out := map[string]int{}
	for _, w := range strings.Fields(strings.ToLower(s)) {
		w = strings.Trim(w, ".,!?;:\"'()[]{}।")
		if w != "" {
			out[w]++
		}
	}
	return out
}

// TranscriptIsEcho: true when >=60% of the transcript's words appear in the
// spoken reply (and the transcript has at least 3 words, so short real
// commands like "stop" are never swallowed as echo).
func TranscriptIsEcho(transcript, spoken string) bool {
	tw := normalizeWords(transcript)
	sw := normalizeWords(spoken)
	total, hit := 0, 0
	for w, n := range tw {
		total += n
		if sw[w] > 0 {
			hit += n
		}
	}
	if total < 3 {
		return false
	}
	return float64(hit)/float64(total) >= 0.6
}

// IsWakeStopPhrase recognises explicit stop phrases (EN/Bangla/roman) that
// end the voice session even mid-flow.
func IsWakeStopPhrase(text string) bool {
	low := " " + strings.ToLower(strings.TrimSpace(text)) + " "
	for _, p := range []string{
		"orbital stop", "orbital thamo", "stop orbital", "thamo orbital",
		"অরবিটাল থামো", "থামো অরবিটাল", "orbital bondho", "অরবিটাল বন্ধ",
	} {
		if strings.Contains(low, p) {
			return true
		}
	}
	return false
}

// CollapseGuards: states where an outside click must NOT collapse the
// expanded panel (user requirement v4.6).
type CollapseGuards struct {
	Recording bool // voice recording/listening
	Working   bool // agent acting / busy
	Approval  bool // approval card pending
	Typing    bool // typing in chat/settings inputs
}

// ShouldCollapseOnOutsideClick: the expanded panel and the Ask-only
// box collapse to the pill bar, never while any guard is active
// (typing in the Ask box guards it, so it never closes mid-type).
// The v7.23 big window NEVER collapses on outside click — it is a
// real window; only minimize/expand/X close it.
func ShouldCollapseOnOutsideClick(state PillState, g CollapseGuards) bool {
	if state != PillExpanded && state != PillAsk {
		return false
	}
	return !g.Recording && !g.Working && !g.Approval && !g.Typing
}
