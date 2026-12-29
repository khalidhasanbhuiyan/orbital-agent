package learning

// opt-in learning share queue. Only anonymized
// instruction / mode-intent / action / success-fail / correction
// rows are queued, and only while the user consent toggle is ON
// (enforced by the caller; default OFF). Screen content, files,
// passwords, personal data and tokens are never queued: sensitive
// rows are dropped whole, and identifiers inside otherwise-safe
// rows are redacted before they touch disk.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type ShareEntry struct {
	ID          string `json:"id"`
	Instruction string `json:"instruction"`
	Mode        string `json:"mode"`   // brain/mode that handled it
	Action      string `json:"action"` // intent/action summary
	Outcome     string `json:"outcome"`
	Correction  string `json:"correction,omitempty"`
	At          string `json:"at"`
}

var (
	redactEmail  = regexp.MustCompile(`[\w.+-]+@[\w-]+(\.[\w-]+)+`)
	redactURL    = regexp.MustCompile(`(?i)\b(https?|ftp)://\S+|\bwww\.\S+`)
	redactWin    = regexp.MustCompile(`(?i)\b[a-z]:\\[^\s"']*`)
	redactUnix   = regexp.MustCompile(`(^|\s)(~|/[\w.-]+)(/[\w.\- ]*)+`)
	redactToken  = regexp.MustCompile(`(?i)\b(orb_|sk-|ghp_|gho_|xox[bap]-)[\w-]*`)
	redactLong   = regexp.MustCompile(`\b\d[\d -]{4,}\d\b`)
	redactQuoted = regexp.MustCompile(`"[^"]{2,}"|'[^']{2,}'`)
)

// Redact strips identifiers from an instruction before queueing.
// Returns "" when the text is sensitive (password/payment/etc.):
// such rows are dropped, never partially kept.
func Redact(text string) string {
	if Sensitive(text) {
		return ""
	}
	s := redactEmail.ReplaceAllString(text, "[email]")
	s = redactURL.ReplaceAllString(s, "[link]")
	s = redactToken.ReplaceAllString(s, "[token]")
	s = redactWin.ReplaceAllString(s, "[path]")
	s = redactUnix.ReplaceAllString(s, "$1[path]")
	s = redactLong.ReplaceAllString(s, "[number]")
	s = redactQuoted.ReplaceAllString(s, "[text]")
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 240 {
		s = s[:240]
		for len(s) > 0 && !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	return s
}

type ShareStore struct {
	mu      sync.Mutex
	path    string
	entries []ShareEntry
}

func NewShare(dir string) *ShareStore {
	s := &ShareStore{path: filepath.Join(dir, "learning-share-queue.json")}
	if data, err := os.ReadFile(s.path); err == nil {
		_ = json.Unmarshal(data, &s.entries)
	}
	return s
}

func (s *ShareStore) saveLocked() {
	data, _ := json.Marshal(s.entries)
	_ = os.MkdirAll(filepath.Dir(s.path), 0o700)
	tmp := s.path + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		_ = os.Rename(tmp, s.path)
	}
}

// Enqueue anonymizes and queues one row. Returns false when the
// instruction is empty or sensitive (dropped, not stored).
func (s *ShareStore) Enqueue(instruction, mode, action, outcome, correction string) bool {
	inst := Redact(instruction)
	if inst == "" {
		return false
	}
	corr := ""
	if correction != "" {
		corr = Redact(correction)
		if corr == "" {
			return false
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = append(s.entries, ShareEntry{
		ID:          time.Now().Format("20060102150405.000000"),
		Instruction: inst, Mode: mode, Action: action,
		Outcome: outcome, Correction: corr,
		At: time.Now().Format(time.RFC3339),
	})
	if len(s.entries) > 200 {
		s.entries = s.entries[len(s.entries)-200:]
	}
	s.saveLocked()
	return true
}

func (s *ShareStore) List() []ShareEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]ShareEntry(nil), s.entries...)
	if out == nil {
		out = []ShareEntry{}
	}
	return out
}

func (s *ShareStore) Delete(id string) bool {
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

func (s *ShareStore) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = nil
	s.saveLocked()
}

// Drain returns the queued rows and clears the queue. Callers must
// only drain after a consented, connected send actually queued.
func (s *ShareStore) Drain() []ShareEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]ShareEntry(nil), s.entries...)
	s.entries = nil
	s.saveLocked()
	if out == nil {
		out = []ShareEntry{}
	}
	return out
}

// DrainIDs removes only the given entry IDs (entries enqueued during
// a sync POST are kept for the next batch, never silently lost).
func (s *ShareStore) DrainIDs(ids map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.entries[:0]
	for _, e := range s.entries {
		if !ids[e.ID] {
			kept = append(kept, e)
		}
	}
	s.entries = kept
	s.saveLocked()
}
