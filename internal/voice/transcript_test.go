package voice

import "testing"

func TestMergeTranscriptDedupe(t *testing.T) {
	cases := []struct{ prev, next, want string }{
		{"", "open windows", "open windows"},
		{"open windows", "", "open windows"},
		{"open windows", "windows settings please", "open windows settings please"},
		{"open windows", "open windows settings", "open windows settings"},
		{"Open Windows,", "windows settings", "Open Windows, settings"},
		{"open windows settings", "settings", "open windows settings"},
		{"hello", "hello", "hello"},
		{"আমি বলছি", "বলছি এখন শোনো", "আমি বলছি এখন শোনো"},
		{"open calculator", "and then close it", "open calculator and then close it"},
		{"one two three", "two three four five", "one two three four five"},
	}
	for _, c := range cases {
		if got := MergeTranscript(c.prev, c.next); got != c.want {
			t.Errorf("Merge(%q,%q)=%q want %q", c.prev, c.next, got, c.want)
		}
	}
}

func TestTranscriptStateMachine(t *testing.T) {
	m := NewTranscriptMachine()
	if m.BeginWorking("x") {
		t.Fatal("working from idle must be rejected")
	}
	m.Start()
	if m.State != TranscriptListening {
		t.Fatal("start -> listening")
	}
	m.Partial("open windows")
	live := m.Partial("windows settings")
	if live != "open windows settings" || m.State != TranscriptListening {
		t.Fatalf("partial live=%q state=%s", live, m.State)
	}
	if m.BeginWorking("") {
		t.Fatal("working before Heard must be rejected (user sees text first)")
	}
	if !m.Finish("open windows settings please") {
		t.Fatal("finish with final text")
	}
	if m.State != TranscriptHeard || m.Final != "open windows settings please" {
		t.Fatalf("heard state=%s final=%q", m.State, m.Final)
	}
	// Stale partial after Heard is ignored.
	m.Partial("garbage chunk")
	if m.Final != "open windows settings please" {
		t.Fatal("stale partial must not change final")
	}
	if !m.BeginWorking("open windows settings") { // user edited it
		t.Fatal("heard -> working")
	}
	if m.Final != "open windows settings" || m.State != TranscriptWorking {
		t.Fatalf("working final=%q state=%s", m.Final, m.State)
	}
	m.Done()
	if m.State != TranscriptIdle {
		t.Fatal("done -> idle")
	}
}

func TestTranscriptFinishFallsBackToPartial(t *testing.T) {
	m := NewTranscriptMachine()
	m.Start()
	m.Partial("calculator kholo")
	if !m.Finish("") {
		t.Fatal("empty final must fall back to live partial")
	}
	if m.Final != "calculator kholo" {
		t.Fatalf("final=%q", m.Final)
	}
	m2 := NewTranscriptMachine()
	m2.Start()
	if m2.Finish("") {
		t.Fatal("no partial + no final = not heard (diagnose, not silent)")
	}
	if m2.State != TranscriptIdle {
		t.Fatal("not-heard returns to idle for diagnosis")
	}
}

func TestTranscriptPauseToggleAndStaleCallbacks(t *testing.T) {
	m := NewTranscriptMachine()
	m.Start()
	m.Partial("open windows")
	// Tap Voice while recording: pause immediately, words kept.
	if !m.Pause() || m.State != TranscriptPaused {
		t.Fatalf("pause state=%s", m.State)
	}
	if m.Live != "open windows" {
		t.Fatalf("paused live=%q, words must stay visible/editable", m.Live)
	}
	// Stale callbacks after pause cannot restart or mutate anything:
	// partial chunk, silence-endpoint finish, working, double-pause.
	if got := m.Partial("settings please"); got != "open windows" {
		t.Fatalf("stale partial mutated live to %q", got)
	}
	if m.Finish("open windows settings") {
		t.Fatal("stale finish after pause must be rejected")
	}
	if m.BeginWorking("") {
		t.Fatal("working from paused must be rejected")
	}
	if m.Pause() {
		t.Fatal("double pause must be rejected")
	}
	if m.State != TranscriptPaused {
		t.Fatalf("state drifted to %s; no auto-restart allowed", m.State)
	}
	// Tap again: resume to a fresh Listening line.
	if !m.Resume() || m.State != TranscriptListening || m.Live != "" {
		t.Fatalf("resume state=%s live=%q", m.State, m.Live)
	}
	if m.Resume() {
		t.Fatal("resume while listening must be rejected")
	}
	m.Partial("calculator kholo")
	if !m.Finish("") || !m.BeginWorking("") {
		t.Fatal("resumed session must complete normally")
	}
	// Pause during Working is not a toggle (Stop/Esc-Esc handles that).
	if m.Pause() {
		t.Fatal("pause from working must be rejected")
	}
}
