// Package wake is the isolated wake-word state machine ("Orbital").
// Failure here can never break voice/chat: it only decides whether a
// transcribed chunk is a clear wake phrase, with consent, cooldown,
// battery/lock pauses and duty-cycle gating. Detection itself is
// local/offline: energy gate in JS + whisper chunk keyword check.
package wake

import (
	"strings"
	"sync"
	"time"
)

type State string

const (
	Off          State = "off"
	NeedsConsent State = "needs_consent"
	Listening    State = "listening" // low-power duty cycle
	Paused       State = "paused"    // battery saver / locked / voice active
	Triggered    State = "triggered"
	Cooldown     State = "cooldown"
)

type Machine struct {
	mu       sync.Mutex
	enabled  bool
	consent  bool
	paused   bool
	pauseWhy string
	lastTrig time.Time
	lastWhy  string
	cooldown time.Duration
	now      func() time.Time
}

func New() *Machine { return &Machine{cooldown: 6 * time.Second, now: time.Now} }

// Enable requires explicit first-run consent (Bangla dialog in UI).
func (m *Machine) Enable(consent bool) State {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !consent && !m.consent {
		return NeedsConsent
	}
	m.consent, m.enabled = true, true
	return m.stateLocked()
}
func (m *Machine) Disable() {
	m.mu.Lock()
	m.enabled = false
	m.mu.Unlock()
}
func (m *Machine) SetConsent(v bool) {
	m.mu.Lock()
	m.consent = v
	if !v {
		m.enabled = false
	}
	m.mu.Unlock()
}

// Pause for battery saver, screen lock, or active voice session.
func (m *Machine) Pause(why string) {
	m.mu.Lock()
	m.paused, m.pauseWhy = true, why
	m.mu.Unlock()
}
func (m *Machine) Resume() {
	m.mu.Lock()
	m.paused, m.pauseWhy = false, ""
	m.mu.Unlock()
}
func (m *Machine) stateLocked() State {
	if !m.enabled {
		if !m.consent {
			return NeedsConsent
		}
		return Off
	}
	if m.paused {
		return Paused
	}
	if !m.lastTrig.IsZero() && m.now().Sub(m.lastTrig) < m.cooldown {
		return Cooldown
	}
	return Listening
}
func (m *Machine) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stateLocked()
}

// DutyCycle: listen window vs sleep, battery-aware. JS uses these to
// run the mic in short bursts instead of always-on full processing.
func DutyCycle(batterySaver bool) (listen, sleep time.Duration) {
	if batterySaver {
		return 1500 * time.Millisecond, 3500 * time.Millisecond
	}
	return 1600 * time.Millisecond, 250 * time.Millisecond
}

// IsWakePhrase: STRICT (v6.3 false-wake fix). Exact "orbital" /
// "অরবিটাল" token only — mishear variants never trigger alone.
// Wake near the start, short chunk (TV/background long speech
// rejected). Hey/Hi prefix allowed. Confidence is energy-derived in
// JS (not ASR confidence), so its gate only rejects near-silence:
// normal speech maxRms ~0.02-0.05 maps to ~0.71-0.80 and must pass;
// the old 0.75 line needed maxRms >= 0.05 and rejected normal speech.
func wakeReason(transcript string, confidence float64) (bool, string) {
	if confidence < 0.60 {
		return false, "low_confidence"
	}
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(transcript)))
	if len(fields) == 0 {
		return false, "empty"
	}
	if len(fields) > 8 {
		return false, "too_long_background_speech"
	}
	for i, tok := range fields {
		tok = strings.Trim(tok, "।.!?,\"'")
		if tok == "orbital" || tok == "অরবিটাল" {
			if i > 2 {
				return false, "wake_not_at_start"
			}
			return true, "exact_token"
		}
	}
	return false, "no_exact_token"
}

func IsWakePhrase(transcript string, confidence float64) bool {
	ok, _ := wakeReason(transcript, confidence)
	return ok
}

// Check evaluates a chunk; on trigger enters cooldown.
func (m *Machine) Check(transcript string, confidence float64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stateLocked() != Listening {
		return false
	}
	ok, why := wakeReason(transcript, confidence)
	m.lastWhy = why
	if !ok {
		return false
	}
	m.lastTrig = m.now()
	return true
}

// ExtractCommand returns the words spoken AFTER the wake word in the
// same breath ("Orbital, notepad kholo" -> "notepad kholo"), so the
// user never has to repeat the command. "" when only the name was said.
func ExtractCommand(transcript string) string {
	fields := strings.Fields(strings.TrimSpace(transcript))
	for i, tok := range fields {
		clean := strings.ToLower(strings.Trim(tok, "।.!?,\"'"))
		switch clean {
		case "orbital", "অরবিটাল":
			rest := strings.Trim(strings.Join(fields[i+1:], " "), " ,।.!?")
			for _, filler := range []string{"shuno ", "শোনো ", "please ", "hey ", "hi "} {
				rest = strings.TrimPrefix(strings.ToLower(rest), filler)
			}
			return strings.TrimSpace(rest)
		}
	}
	return ""
}

// LastReason: diagnostics for false-trigger investigation
// (exact_token / low_confidence / no_exact_token / too_long...).
func (m *Machine) LastReason() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastWhy
}
