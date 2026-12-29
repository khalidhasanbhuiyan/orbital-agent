package voice

import "strings"

// v3.6 live interim transcript: what the user says appears same-to-same
// in front of them WHILE speaking, then the action runs.
//
// Whisper is chunked: every ~1.6s the JS recorder sends an overlapping
// ~4s audio window for a partial transcription, and partial texts are
// merged with word-overlap dedupe (MergeTranscript) into the live line.
// The final full-clip transcript is shown editable (Heard: '...') before
// Working. This file is the tested reference; app.js mirrors it.

const (
	// Partial cadence/window (JS recorder): step 1.6s, window 4s, so
	// consecutive windows overlap by ~2.4s and no word falls in a gap.
	PartialStepMS   = 1600
	PartialWindowMS = 4000
)

// normalizeWord for overlap comparison: case/punctuation-insensitive,
// Bangla-safe (only ASCII punctuation + danda trimmed).
func normalizeWord(w string) string {
	return strings.Trim(strings.ToLower(w), ".,!?;:\"'()[]{}।…")
}

// MergeTranscript merges a new partial-window transcript into the live
// transcript, deduping the overlapping words the two windows share.
//
//	"open windows" + "windows settings please" -> "open windows settings please"
//	"open windows" + "open windows settings"    -> "open windows settings"
//	"" + "hello" -> "hello";  "hello" + "" -> "hello"
//
// The longest suffix of prev that is a prefix of next (word-wise,
// normalized) is dropped from next. If next already contains prev as a
// prefix, next wins (whisper revised earlier words).
func MergeTranscript(prev, next string) string {
	prev = strings.TrimSpace(prev)
	next = strings.TrimSpace(next)
	if prev == "" {
		return next
	}
	if next == "" || prev == next {
		return prev
	}
	pw := strings.Fields(prev)
	nw := strings.Fields(next)
	// next is a fuller revision starting with prev's words.
	if len(nw) >= len(pw) {
		same := true
		for i := range pw {
			if normalizeWord(pw[i]) != normalizeWord(nw[i]) {
				same = false
				break
			}
		}
		if same {
			return next
		}
	}
	maxOverlap := len(pw)
	if len(nw) < maxOverlap {
		maxOverlap = len(nw)
	}
	for overlap := maxOverlap; overlap > 0; overlap-- {
		match := true
		for i := 0; i < overlap; i++ {
			if normalizeWord(pw[len(pw)-overlap+i]) != normalizeWord(nw[i]) {
				match = false
				break
			}
		}
		if match {
			if overlap == len(nw) {
				return prev // next adds nothing new
			}
			return prev + " " + strings.Join(nw[overlap:], " ")
		}
	}
	return prev + " " + next
}

// TranscriptState is the live-transcript status shown in the pill:
// Listening -> Heard: '...' -> Working. Never a silent "Recording".
type TranscriptState string

const (
	TranscriptIdle      TranscriptState = "idle"
	TranscriptListening TranscriptState = "listening"
	TranscriptHeard     TranscriptState = "heard"
	TranscriptWorking   TranscriptState = "working"
	TranscriptPaused    TranscriptState = "paused"
)

// TranscriptMachine tracks state + live/final text. Partial updates only
// count while listening; Working is reachable only from Heard (the user
// always sees what was heard before the action runs).
type TranscriptMachine struct {
	State TranscriptState
	Live  string // merged partial text, shown live while listening
	Final string // final transcript, shown editable in Heard
}

func NewTranscriptMachine() *TranscriptMachine {
	return &TranscriptMachine{State: TranscriptIdle}
}

// Start begins listening with a clean live line.
func (m *TranscriptMachine) Start() {
	m.State = TranscriptListening
	m.Live = ""
	m.Final = ""
}

// Partial merges one partial-window transcript into the live line.
// Ignored outside Listening (stale chunk after finish/stop).
func (m *TranscriptMachine) Partial(text string) string {
	if m.State != TranscriptListening {
		return m.Live
	}
	m.Live = MergeTranscript(m.Live, text)
	return m.Live
}

// Finish moves Listening -> Heard with the final transcript. An empty
// final falls back to the live partial text (voice was taken even if the
// last clip transcribed empty); both empty returns false (diagnose).
func (m *TranscriptMachine) Finish(final string) bool {
	if m.State != TranscriptListening {
		return false
	}
	final = strings.TrimSpace(final)
	if final == "" {
		final = m.Live
	}
	if final == "" {
		m.State = TranscriptIdle
		return false
	}
	m.Final = final
	m.Live = final
	m.State = TranscriptHeard
	return true
}

// BeginWorking moves Heard -> Working (action runs on Final, possibly
// user-edited). From any other state it is rejected.
func (m *TranscriptMachine) BeginWorking(edited string) bool {
	if m.State != TranscriptHeard {
		return false
	}
	if strings.TrimSpace(edited) != "" {
		m.Final = strings.TrimSpace(edited)
	}
	m.State = TranscriptWorking
	return true
}

// Pause is the Voice-button toggle while recording: Listening/Heard ->
// Paused immediately. Live words are kept (shown editable); stale partial
// chunks arriving after Pause are ignored by Partial's state check, and
// nothing auto-restarts — only Resume (user tap) returns to Listening.
func (m *TranscriptMachine) Pause() bool {
	if m.State != TranscriptListening && m.State != TranscriptHeard {
		return false
	}
	m.State = TranscriptPaused
	return true
}

// Resume is the user tapping Voice again: Paused -> Listening, fresh line.
func (m *TranscriptMachine) Resume() bool {
	if m.State != TranscriptPaused {
		return false
	}
	m.Start()
	return true
}

// Done returns to Idle after Working (or aborts from anywhere).
func (m *TranscriptMachine) Done() {
	m.State = TranscriptIdle
}
