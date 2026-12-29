// Package learning: local-only lessons. Records command/intent/
// outcome and user corrections. Never records passwords, payment,
// personal data, or screen content; sensitive commands are skipped.
package learning

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

type Entry struct {
	ID         string `json:"id"`
	Command    string `json:"command"`
	Intent     string `json:"intent"`
	Outcome    string `json:"outcome"` // done|failed|needs_confirm|reply|correction
	Correction string `json:"correction,omitempty"`
	At         string `json:"at"`
}

type Store struct {
	mu      sync.Mutex
	path    string
	entries []Entry
}

func New(dir string) *Store {
	s := &Store{path: filepath.Join(dir, "learning.json")}
	if data, err := os.ReadFile(s.path); err == nil {
		_ = json.Unmarshal(data, &s.entries)
	}
	return s
}

// sensitiveRe: credential/payment words (incl. passwd/pwd spellings),
// emails, and digit runs of 6+ digits even when spaced or hyphenated
// ("1 2 3 4 5 6", "1234-5678") — an OTP/card read aloud in pieces
// is still a secret (Arena audit).
var sensitiveRe = regexp.MustCompile(`(?i)\b(password|passwd|pwd|passcode|otp|pin|cvv|card|bank|bkash|nagad|payment|pay|secret|token|api[_ -]?key|credential)\b|পাসওয়ার্ড|বিকাশ|নগদ|পেমেন্ট|[\w.+-]+@[\w-]+\.[\w.]+|\b\d(?:[ -]?\d){5,}\b`)

func Sensitive(text string) bool { return sensitiveRe.MatchString(text) }

func normalize(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(s))), " ")
}

// CorrectionOf extracts "no, I meant X" style corrections.
func CorrectionOf(text string) (string, bool) {
	t := strings.TrimSpace(text)
	low := strings.ToLower(t)
	for _, p := range []string{"no, i meant ", "no i meant ", "correction: ", "i meant ", "na, ami ", "na ami "} {
		if strings.HasPrefix(low, p) {
			rest := strings.TrimSpace(t[len(p):])
			rest = strings.TrimSuffix(rest, " bolte cheyechilam")
			rest = strings.TrimSuffix(rest, " bolte cheyechilm")
			if rest != "" {
				return rest, true
			}
		}
	}
	for _, suf := range []string{" bolte cheyechilam", " bolte cheyechilm"} {
		if strings.HasSuffix(low, suf) {
			rest := strings.TrimSpace(t[:len(t)-len(suf)])
			rest = strings.TrimPrefix(strings.ToLower(rest), "na ")
			if rest != "" {
				return rest, true
			}
		}
	}
	return "", false
}

func (s *Store) saveLocked() {
	data, _ := json.Marshal(s.entries)
	_ = os.MkdirAll(filepath.Dir(s.path), 0o700)
	tmp := s.path + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		_ = os.Rename(tmp, s.path)
	}
}

// Record appends one lesson (cap 500, dedupe same command+outcome).
// Command and correction are Redacted before they touch the store
// (Arena audit): identifiers inside an otherwise-safe command are
// stripped, and a sensitive command/correction is dropped whole.
func (s *Store) Record(command, intent, outcome, correction string) bool {
	command = Redact(command)
	if command == "" {
		return false
	}
	if correction != "" {
		correction = Redact(correction)
		if correction == "" {
			return false
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, e := range s.entries {
		if normalize(e.Command) == normalize(command) && e.Outcome == outcome {
			s.entries[i].Intent, s.entries[i].Correction = intent, correction
			s.entries[i].At = time.Now().Format(time.RFC3339)
			s.saveLocked()
			return true
		}
	}
	s.entries = append(s.entries, Entry{
		ID: time.Now().Format("20060102150405.000000"), Command: command,
		Intent: intent, Outcome: outcome, Correction: correction,
		At: time.Now().Format(time.RFC3339),
	})
	if len(s.entries) > 500 {
		s.entries = s.entries[len(s.entries)-500:]
	}
	s.saveLocked()
	return true
}

// LessonFor returns the corrected command for an exact repeat.
func (s *Store) LessonFor(command string) string {
	command = Redact(command) // stored form is redacted; match that
	if command == "" {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.entries) - 1; i >= 0; i-- {
		e := s.entries[i]
		if e.Correction != "" && normalize(e.Command) == normalize(command) {
			return e.Correction
		}
	}
	return ""
}

func (s *Store) List() []Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]Entry(nil), s.entries...)
	if out == nil {
		out = []Entry{}
	}
	return out
}

func (s *Store) Delete(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, e := range s.entries {
		if e.ID == id {
			s.entries = append(s.entries[:i], s.entries[i+1:]...)
			s.saveLocked()
			return true
		}
	}
	return false
}

func (s *Store) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = nil
	s.saveLocked()
}
