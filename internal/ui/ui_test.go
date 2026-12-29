package ui

import (
	"strings"
	"testing"
	"time"
)

// --- Pill state machine ----------------------------------------------------

func TestPillValidTransitions(t *testing.T) {
	cases := []struct{ from, to PillState }{
		{PillOrb, PillBar}, {PillOrb, PillExpanded}, {PillOrb, PillListening},
		{PillBar, PillOrb}, {PillBar, PillExpanded}, {PillBar, PillListening}, {PillBar, PillWorking},
		{PillExpanded, PillOrb}, {PillExpanded, PillBar}, {PillExpanded, PillWorking},
		{PillListening, PillWorking}, {PillListening, PillOrb},
		{PillWorking, PillListening}, {PillWorking, PillOrb}, {PillWorking, PillExpanded},
		{PillOrb, PillOrb}, {PillWorking, PillWorking}, // same-state no-op
	}
	for _, c := range cases {
		m := NewPillMachine(c.from)
		if err := m.Transition(c.to); err != nil {
			t.Errorf("%s -> %s: unexpected error %v", c.from, c.to, err)
		}
		if m.State() != c.to {
			t.Errorf("%s -> %s: state = %s", c.from, c.to, m.State())
		}
	}
}

func TestPillInvalidTransitionsRejected(t *testing.T) {
	// Orb -> Working: agent must surface before acting.
	m := NewPillMachine(PillOrb)
	if err := m.Transition(PillWorking); err == nil {
		t.Fatal("orb -> working should be rejected")
	}
	if m.State() != PillOrb {
		t.Fatalf("state changed on rejected transition: %s", m.State())
	}
	// Unknown states.
	for _, bad := range []PillState{"", "huge", "PILL", "minimized"} {
		if err := m.Transition(bad); err == nil {
			t.Errorf("transition to %q should be rejected", bad)
		}
		if bad.Valid() {
			t.Errorf("%q should not be Valid", bad)
		}
	}
	if CanPillTransition(PillOrb, PillWorking) {
		t.Error("CanPillTransition(orb, working) = true, want false")
	}
	// Unknown initial state falls back to orb.
	if got := NewPillMachine("bogus").State(); got != PillOrb {
		t.Errorf("bogus initial = %s, want orb", got)
	}
}

func TestPillToggleAndSizes(t *testing.T) {
	m := NewPillMachine(PillOrb)
	if got := m.Toggle(); got != PillBar {
		t.Errorf("toggle from orb = %s, want pill", got)
	}
	if got := m.Toggle(); got != PillOrb {
		t.Errorf("toggle from pill = %s, want orb", got)
	}
	for _, s := range []PillState{PillExpanded, PillListening, PillWorking} {
		m2 := NewPillMachine(s)
		if got := m2.Toggle(); got != PillOrb {
			t.Errorf("toggle from %s = %s, want orb (minimize-to-orb)", s, got)
		}
	}
	sizes := map[PillState][2]int{
		PillOrb: {48, 48}, PillBar: {288, 52}, PillExpanded: {340, 440},
		PillListening: {288, 52}, PillWorking: {288, 52},
	}
	for s, want := range sizes {
		if w, h := PillSize(s); w != want[0] || h != want[1] {
			t.Errorf("PillSize(%s) = %dx%d, want %dx%d", s, w, h, want[0], want[1])
		}
	}
}

// --- Esc tracker -----------------------------------------------------------

func TestEscDoublePress(t *testing.T) {
	base := time.Unix(1000, 0)
	tr := NewEscTracker()
	if tr.Press(base) {
		t.Fatal("first Esc should not fire")
	}
	if !tr.Press(base.Add(400 * time.Millisecond)) {
		t.Fatal("second Esc within 1s should fire")
	}
	// After firing, a third press starts a fresh pair.
	if tr.Press(base.Add(600 * time.Millisecond)) {
		t.Fatal("third Esc should be a fresh first press")
	}
	if !tr.Press(base.Add(900 * time.Millisecond)) {
		t.Fatal("fourth Esc should complete the new pair")
	}
}

func TestEscTooSlowAndBoundary(t *testing.T) {
	base := time.Unix(1000, 0)
	tr := NewEscTracker()
	tr.Press(base)
	if tr.Press(base.Add(EscWindow + time.Millisecond)) {
		t.Fatal("Esc pair slower than 1s should not fire")
	}
	// That slow press is now the first of a new pair; exactly 1s later fires.
	if !tr.Press(base.Add(2*EscWindow + time.Millisecond)) {
		t.Fatal("Esc exactly 1s after previous should fire")
	}
	// Clock going backwards never fires.
	tr2 := NewEscTracker()
	tr2.Press(base.Add(time.Second))
	if tr2.Press(base) {
		t.Fatal("backwards clock should not fire")
	}
}

func TestEscIgnoredWhileTyping(t *testing.T) {
	base := time.Unix(1000, 0)
	tr := NewEscTracker()
	tr.Press(base) // pending first press
	tr.SetTyping(true)
	if tr.Press(base.Add(200 * time.Millisecond)) {
		t.Fatal("Esc while typing must be ignored")
	}
	tr.SetTyping(false)
	// Pending press was discarded: this is a fresh first press.
	if tr.Press(base.Add(300 * time.Millisecond)) {
		t.Fatal("pre-typing press must not pair after typing")
	}
	if !tr.Press(base.Add(500 * time.Millisecond)) {
		t.Fatal("pair after typing should fire")
	}
	// Explicit-flag form.
	tr2 := NewEscTracker()
	if tr2.PressWithTyping(base, true) {
		t.Fatal("typing press should not fire")
	}
	if tr2.PressWithTyping(base.Add(100*time.Millisecond), false) {
		t.Fatal("should be fresh first press after typing")
	}
	if !tr2.PressWithTyping(base.Add(200*time.Millisecond), false) {
		t.Fatal("pair should fire")
	}
}

// --- Snap ------------------------------------------------------------------

func TestSnapPositionZones(t *testing.T) {
	// 1920x1080 screen, pill 440x76.
	cases := []struct {
		x, y     int
		wantX    int
		wantY    int
		wantZone SnapZone
	}{
		{40, 30, SnapMargin, SnapTop, SnapTopLeft},                     // left third
		{740, 30, (1920 - 440) / 2, SnapTop, SnapTopCenter},            // centre
		{1440, 30, 1920 - 440 - SnapMargin, SnapTop, SnapTopRight},     // right third
		{740, SnapThreshold, (1920 - 440) / 2, SnapTop, SnapTopCenter}, // boundary snaps
		{740, SnapThreshold + 1, 740, SnapThreshold + 1, SnapNone},     // below threshold: keep
		{5000, 500, 1920 - 440, 500, SnapNone},                         // clamped on-screen
		{-100, 500, 0, 500, SnapNone},                                  // clamped left
		{100, 5000, 100, 1080 - 76, SnapNone},                          // clamped bottom
	}
	for _, c := range cases {
		x, y, zone := SnapPosition(1920, 1080, 440, 76, c.x, c.y)
		if x != c.wantX || y != c.wantY || zone != c.wantZone {
			t.Errorf("SnapPosition(...,%d,%d) = (%d,%d,%s), want (%d,%d,%s)",
				c.x, c.y, x, y, zone, c.wantX, c.wantY, c.wantZone)
		}
	}
	// Orb (76x76) docks too; degenerate inputs don't explode.
	if x, y, zone := SnapPosition(1920, 1080, 76, 76, 1800, 10); zone != SnapTopRight || x != 1920-76-SnapMargin || y != SnapTop {
		t.Errorf("orb snap = (%d,%d,%s)", x, y, zone)
	}
	if _, _, zone := SnapPosition(0, 0, 0, 0, 100, 10); zone == "" {
		t.Error("degenerate snap returned empty zone")
	}
	if x, y := TopCenterPosition(1920, 440); x != 740 || y != SnapTop {
		t.Errorf("TopCenterPosition = (%d,%d), want (740,%d)", x, y, SnapTop)
	}
}

// --- Action speed ----------------------------------------------------------

func TestActionSpeedTimings(t *testing.T) {
	d, b, f := SpeedDeliberate.Timing(), SpeedBalanced.Timing(), SpeedFast.Timing()
	if !(d.HighlightDwellMS > b.HighlightDwellMS && b.HighlightDwellMS > f.HighlightDwellMS) {
		t.Errorf("dwell ordering wrong: %d %d %d", d.HighlightDwellMS, b.HighlightDwellMS, f.HighlightDwellMS)
	}
	if !(d.CursorStepDelayMS > b.CursorStepDelayMS && b.CursorStepDelayMS > f.CursorStepDelayMS) {
		t.Error("cursor delay ordering wrong")
	}
	if !(d.TypingDelayMS > b.TypingDelayMS && b.TypingDelayMS > f.TypingDelayMS) {
		t.Error("typing delay ordering wrong")
	}
	if b.HighlightDwell() != 450*time.Millisecond {
		t.Errorf("balanced dwell = %v", b.HighlightDwell())
	}
	// Unknown speed paces as balanced, never fast.
	if got := ActionSpeed("turbo").Timing(); got != b {
		t.Errorf("unknown speed timing = %+v, want balanced %+v", got, b)
	}
}

func TestParseActionSpeed(t *testing.T) {
	for in, want := range map[string]ActionSpeed{
		"deliberate": SpeedDeliberate, " Balanced ": SpeedBalanced, "FAST": SpeedFast,
	} {
		got, ok := ParseActionSpeed(in)
		if !ok || got != want {
			t.Errorf("ParseActionSpeed(%q) = %s,%v want %s,true", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "turbo", "slow"} {
		got, ok := ParseActionSpeed(in)
		if ok || got != SpeedBalanced {
			t.Errorf("ParseActionSpeed(%q) = %s,%v want balanced,false", in, got, ok)
		}
	}
	if TimingFor("fast") != SpeedFast.Timing() || TimingFor("junk") != SpeedBalanced.Timing() {
		t.Error("TimingFor mismatch")
	}
}

// --- Overlay validation ----------------------------------------------------

func TestOverlayValidateClamps(t *testing.T) {
	cmd, err := OverlayCmd{Kind: " Circle ", X: -50, Y: 99999, Radius: 9999, DurationMS: 99999, Text: "stray"}.Validate(1920, 1080)
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Kind != OverlayCircle || cmd.X != 0 || cmd.Y != 1079 {
		t.Errorf("clamped cmd = %+v", cmd)
	}
	if cmd.Radius != overlayMaxRadius || cmd.DurationMS != overlayMaxDuration {
		t.Errorf("radius/duration not clamped: %+v", cmd)
	}
	if cmd.Text != "stray" {
		t.Errorf("overlay text should be preserved, got %q", cmd.Text)
	}
	// Defaults.
	cmd, err = OverlayCmd{Kind: OverlayPointer, X: 100, Y: 100}.Validate(1920, 1080)
	if err != nil || cmd.Radius != overlayDefaultRadius || cmd.DurationMS != overlayDefaultDuration {
		t.Errorf("defaults = %+v, %v", cmd, err)
	}
	// Arrow auto-tail.
	cmd, err = OverlayCmd{Kind: OverlayArrow, X: 500, Y: 400}.Validate(1920, 1080)
	if err != nil || cmd.X2 != 410 || cmd.Y2 != 310 {
		t.Errorf("arrow auto-tail = %+v, %v", cmd, err)
	}
	// Arrow explicit tail clamped.
	cmd, _ = OverlayCmd{Kind: OverlayArrow, X: 10, Y: 10, X2: -5, Y2: 5000}.Validate(1920, 1080)
	if cmd.X2 != 0 || cmd.Y2 != 1079 {
		t.Errorf("arrow tail clamp = %+v", cmd)
	}
	// Clear ignores everything else.
	cmd, err = OverlayCmd{Kind: OverlayClear, X: 5, Text: "x"}.Validate(1920, 1080)
	if err != nil || cmd.Kind != OverlayClear || cmd.X != 0 || cmd.Text != "" || cmd.Items != nil {
		t.Errorf("clear = %+v, %v", cmd, err)
	}
}

func TestOverlayValidateRejects(t *testing.T) {
	for _, c := range []OverlayCmd{
		{Kind: "laser", X: 1, Y: 1},
		{Kind: "", X: 1, Y: 1},
		{Kind: OverlayNote, X: 1, Y: 1},              // note without text
		{Kind: OverlayNote, X: 1, Y: 1, Text: "   "}, // whitespace-only note
	} {
		if _, err := c.Validate(1920, 1080); err == nil {
			t.Errorf("Validate(%+v) should error", c)
		}
	}
	// Long note text truncated to the rune cap.
	long := strings.Repeat("অ", overlayMaxTextRunes+50)
	cmd, err := OverlayCmd{Kind: OverlayNote, X: 1, Y: 1, Text: long}.Validate(1920, 1080)
	if err != nil {
		t.Fatal(err)
	}
	if n := len([]rune(cmd.Text)); n != overlayMaxTextRunes {
		t.Errorf("note runes = %d, want %d", n, overlayMaxTextRunes)
	}
}

// --- Guide mode ------------------------------------------------------------

func TestGuideModeDecision(t *testing.T) {
	for _, action := range []string{"click", "type", "key", "shell", "open", "scroll"} {
		d := DecideAction(true, action)
		if !d.ShowOverlay || d.Perform {
			t.Errorf("guide DecideAction(%q) = %+v, want show-only", action, d)
		}
		if ShouldPerform(true, action) {
			t.Errorf("guide ShouldPerform(%q) = true", action)
		}
		d = DecideAction(false, action)
		if !d.ShowOverlay || !d.Perform {
			t.Errorf("normal DecideAction(%q) = %+v, want show+perform", action, d)
		}
	}
	// Unknown actions never perform, in either mode.
	for _, guide := range []bool{true, false} {
		d := DecideAction(guide, "format_disk")
		if d.Perform || d.ShowOverlay {
			t.Errorf("unknown action guide=%v = %+v, want neither", guide, d)
		}
	}
}

// --- Voice state machine ---------------------------------------------------

func mustVoice(t *testing.T, m *VoiceMachine, ev VoiceEvent, want VoiceState) {
	t.Helper()
	got, err := m.Handle(ev)
	if err != nil {
		t.Fatalf("Handle(%s) from %s: %v", ev, m.State(), err)
	}
	if got != want || m.State() != want {
		t.Fatalf("Handle(%s) = %s, want %s", ev, got, want)
	}
}

func TestVoiceHappyPathAutoResume(t *testing.T) {
	m := NewVoiceMachine()
	if m.State() != VoiceIdle {
		t.Fatalf("initial = %s, want idle", m.State())
	}
	mustVoice(t, m, VoiceEventStart, VoiceListening)
	mustVoice(t, m, VoiceEventCommandReady, VoiceWorking)
	mustVoice(t, m, VoiceEventReplyReady, VoiceSpeaking)
	// TTS finished: mic re-opens automatically (hands-free loop).
	mustVoice(t, m, VoiceEventReplyDone, VoiceListening)
	// And the loop continues.
	mustVoice(t, m, VoiceEventCommandReady, VoiceWorking)
	mustVoice(t, m, VoiceEventReplyReady, VoiceSpeaking)
	mustVoice(t, m, VoiceEventReplyDone, VoiceListening)
}

func TestVoiceInterruptSteerAndBargeIn(t *testing.T) {
	m := NewVoiceMachine()
	mustVoice(t, m, VoiceEventStart, VoiceListening)
	mustVoice(t, m, VoiceEventCommandReady, VoiceWorking)
	mustVoice(t, m, VoiceEventInterrupt, VoiceListening) // steer mid-task
	mustVoice(t, m, VoiceEventCommandReady, VoiceWorking)
	mustVoice(t, m, VoiceEventReplyReady, VoiceSpeaking)
	mustVoice(t, m, VoiceEventInterrupt, VoiceListening) // barge-in over TTS
}

func TestVoiceMuteToggle(t *testing.T) {
	m := NewVoiceMachine()
	mustVoice(t, m, VoiceEventStart, VoiceListening)
	mustVoice(t, m, VoiceEventToggleMute, VoiceMuted)
	mustVoice(t, m, VoiceEventToggleMute, VoiceListening)
	mustVoice(t, m, VoiceEventMute, VoiceMuted)
	mustVoice(t, m, VoiceEventUnmute, VoiceListening)
	// Mute is only from listening: not while working/speaking.
	mustVoice(t, m, VoiceEventCommandReady, VoiceWorking)
	if _, err := m.Handle(VoiceEventMute); err == nil {
		t.Fatal("mute while working should be rejected")
	}
	if m.State() != VoiceWorking {
		t.Fatalf("state changed on rejected mute: %s", m.State())
	}
}

func TestVoiceWaveformEndToIdle(t *testing.T) {
	m := NewVoiceMachine()
	mustVoice(t, m, VoiceEventStart, VoiceListening)
	mustVoice(t, m, VoiceEventWaveformEnd, VoiceIdle) // mic session ended, no command
	// Also from muted.
	mustVoice(t, m, VoiceEventStart, VoiceListening)
	mustVoice(t, m, VoiceEventMute, VoiceMuted)
	mustVoice(t, m, VoiceEventWaveformEnd, VoiceIdle)
	// Waveform-end is not how speaking ends (reply_done auto-resumes instead).
	mustVoice(t, m, VoiceEventStart, VoiceListening)
	mustVoice(t, m, VoiceEventCommandReady, VoiceWorking)
	mustVoice(t, m, VoiceEventReplyReady, VoiceSpeaking)
	if _, err := m.Handle(VoiceEventWaveformEnd); err == nil {
		t.Fatal("waveform_end while speaking should be rejected (use reply_done/stop)")
	}
	mustVoice(t, m, VoiceEventStop, VoiceIdle)
}

func TestVoiceErrorRetry(t *testing.T) {
	for _, reach := range []struct {
		name  string
		steps []VoiceEvent
	}{
		{"listening", []VoiceEvent{VoiceEventStart}},
		{"working", []VoiceEvent{VoiceEventStart, VoiceEventCommandReady}},
		{"speaking", []VoiceEvent{VoiceEventStart, VoiceEventCommandReady, VoiceEventReplyReady}},
		{"muted", []VoiceEvent{VoiceEventStart, VoiceEventMute}},
	} {
		m := NewVoiceMachine()
		for _, ev := range reach.steps {
			if _, err := m.Handle(ev); err != nil {
				t.Fatalf("%s: %v", reach.name, err)
			}
		}
		mustVoice(t, m, VoiceEventError, VoiceError)
		mustVoice(t, m, VoiceEventRetry, VoiceListening)
	}
	// Error state: only retry/start/stop.
	m := NewVoiceMachine()
	mustVoice(t, m, VoiceEventStart, VoiceListening)
	mustVoice(t, m, VoiceEventError, VoiceError)
	if _, err := m.Handle(VoiceEventCommandReady); err == nil {
		t.Fatal("command_ready in error state should be rejected")
	}
	mustVoice(t, m, VoiceEventStop, VoiceIdle)
}

func TestVoiceInvalidTransitions(t *testing.T) {
	cases := []struct {
		steps []VoiceEvent
		bad   VoiceEvent
	}{
		{nil, VoiceEventCommandReady},
		{nil, VoiceEventReplyReady},
		{nil, VoiceEventMute},
		{nil, VoiceEventRetry},
		{[]VoiceEvent{VoiceEventStart}, VoiceEventReplyReady},
		{[]VoiceEvent{VoiceEventStart}, VoiceEventReplyDone},
		{[]VoiceEvent{VoiceEventStart, VoiceEventCommandReady}, VoiceEventCommandReady},
		{[]VoiceEvent{VoiceEventStart, VoiceEventCommandReady}, VoiceEventStart},
	}
	for _, c := range cases {
		m := NewVoiceMachine()
		for _, ev := range c.steps {
			if _, err := m.Handle(ev); err != nil {
				t.Fatal(err)
			}
		}
		before := m.State()
		if m.CanHandle(c.bad) {
			t.Errorf("CanHandle(%s) in %s = true, want false", c.bad, before)
		}
		if _, err := m.Handle(c.bad); err == nil {
			t.Errorf("Handle(%s) in %s should be rejected", c.bad, before)
		}
		if m.State() != before {
			t.Errorf("state changed on rejected %s: %s -> %s", c.bad, before, m.State())
		}
	}
	// Stop is universal.
	for _, steps := range [][]VoiceEvent{
		nil,
		{VoiceEventStart},
		{VoiceEventStart, VoiceEventCommandReady},
		{VoiceEventStart, VoiceEventCommandReady, VoiceEventReplyReady},
		{VoiceEventStart, VoiceEventMute},
	} {
		m := NewVoiceMachine()
		for _, ev := range steps {
			_, _ = m.Handle(ev)
		}
		mustVoice(t, m, VoiceEventStop, VoiceIdle)
	}
	if !VoiceListening.IsActive() || VoiceIdle.IsActive() || VoiceMuted.IsActive() {
		t.Error("IsActive wrong")
	}
}

// --- Endpointing -----------------------------------------------------------

func TestEndpointing(t *testing.T) {
	cases := []struct {
		silence, speech time.Duration
		want            bool
	}{
		{700 * time.Millisecond, 250 * time.Millisecond, true}, // exact thresholds
		{2 * time.Second, time.Second, true},
		{699 * time.Millisecond, time.Second, false}, // pause too short
		{time.Second, 249 * time.Millisecond, false}, // barely spoke (cough)
		{time.Second, 0, false},                      // silence only
		{0, 5 * time.Second, false},                  // still talking
	}
	for _, c := range cases {
		if got := CommandReady(c.silence, c.speech); got != c.want {
			t.Errorf("CommandReady(%v, %v) = %v, want %v", c.silence, c.speech, got, c.want)
		}
		if got := EndpointReadyMS(int(c.silence.Milliseconds()), int(c.speech.Milliseconds())); got != c.want {
			t.Errorf("EndpointReadyMS(%v, %v) = %v, want %v", c.silence, c.speech, got, c.want)
		}
	}
	// Custom thresholds; zero values fall back to defaults.
	fast := EndpointConfig{SilenceThreshold: 300 * time.Millisecond, MinSpeech: 100 * time.Millisecond}
	if !fast.Ready(300*time.Millisecond, 100*time.Millisecond) {
		t.Error("custom endpoint should be ready")
	}
	if (EndpointConfig{}).Ready(700*time.Millisecond, 250*time.Millisecond) != true {
		t.Error("zero config should use defaults")
	}
}

// --- Manager stub behaviour (also exercises shared API off Windows) --------

func TestManagerSmoke(t *testing.T) {
	m := NewManager(Callbacks{})
	defer m.Close()
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	if !m.Started() || m.HotkeyError() != nil {
		t.Fatal("manager should report started, no hotkey error")
	}
	if err := m.Overlay(OverlayCmd{Kind: OverlayCircle, X: 10, Y: 10}); err != nil {
		t.Fatal(err)
	}
	if last, ok := m.LastOverlay(); !ok || last.Kind != OverlayCircle {
		t.Fatalf("LastOverlay = %+v, %v", last, ok)
	}
	if err := m.Overlay(OverlayCmd{Kind: "laser"}); err == nil {
		t.Fatal("invalid overlay should error")
	}
	if err := m.StylePillWindow("Orbital"); err != nil {
		// On Windows there is no such window in tests; that is the honest error.
		if err != ErrPillWindowNotFound {
			t.Fatal(err)
		}
		t.Skip("no pill window on this machine (Windows): rest is stub-only")
	}
	if _, _, _, err := m.MovePill(10, 0, true); err != nil {
		t.Fatal(err)
	}
	// v3.6: starts expanded; expanded -> working is valid.
	if err := m.ResizePill(PillWorking); err != nil {
		t.Fatal(err)
	}
	if err := m.ResizePill(PillBar); err != nil {
		t.Fatal(err)
	}
	if state, err := m.TogglePill(); err != nil || state != PillOrb {
		t.Fatalf("TogglePill = %s, %v", state, err)
	}
	m.SetTyping(true)
	m.SetTyping(false)
	m.Close()
	m.Close() // idempotent
	if err := m.Overlay(OverlayCmd{Kind: OverlayClear}); err != ErrClosed {
		t.Fatalf("overlay after close = %v, want ErrClosed", err)
	}
}

// v7.24.1: toggle from surfaced lands on orb, next toggle restores
// that same surfaced state (big window must come back as big).
func TestPillToggleSyncSequence(t *testing.T) {
	for _, from := range []PillState{PillBar, PillExpanded, PillListening, PillWorking} {
		m := NewPillMachine(from)
		if got := m.Toggle(); got != PillOrb {
			t.Fatalf("Toggle from %s = %s want orb", from, got)
		}
		if got := m.Toggle(); got != from {
			t.Fatalf("second Toggle = %s want %s (restore)", got, from)
		}
	}
}

// Audit #3: mic gated while speaking + cooldown; echo transcript rejected.
func TestVoiceGateEcho(t *testing.T) {
	g := NewVoiceGate()
	now := time.Now()
	if !g.CanListen(now) {
		t.Fatal("idle gate must allow listening")
	}
	g.BeginSpeak("Notepad opened. What next?")
	if g.CanListen(now) {
		t.Fatal("mic must be gated while speaking")
	}
	g.EndSpeak(now)
	if g.CanListen(now.Add(100 * time.Millisecond)) {
		t.Fatal("mic must stay gated during echo cooldown")
	}
	if !g.CanListen(now.Add(EchoCooldown + time.Millisecond)) {
		t.Fatal("mic must reopen after cooldown")
	}
	if !g.IsEcho("notepad opened what next") {
		t.Fatal("own reply transcript must be echo")
	}
	if g.IsEcho("open calculator please now") {
		t.Fatal("real command must not be echo")
	}
	if g.IsEcho("stop") {
		t.Fatal("short command must never be swallowed as echo")
	}
	if !IsWakeStopPhrase("Orbital thamo") || !IsWakeStopPhrase("অরবিটাল থামো") {
		t.Fatal("wake stop phrases must match")
	}
	if IsWakeStopPhrase("open notepad") {
		t.Fatal("normal command is not wake stop")
	}
}
