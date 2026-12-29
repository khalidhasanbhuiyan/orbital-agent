package updater

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"orbital-agent/internal/config"
)

// Pending-update marker (v7.21): written before the install swap,
// cleared by the NEW version once it is healthy, or cleared with a
// one-time failure note if the old version is still running. This
// ends the "Stopped: update not installed" loop: a failed update
// stops, says one specific reason, and never retries by itself.
type pendingUpdate struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Stage string `json:"stage"`
	At    string `json:"at"`
}

// pendingPathForTest overrides the marker location in tests.
var pendingPathForTest string

func pendingPath() string {
	if pendingPathForTest != "" {
		return pendingPathForTest
	}
	return filepath.Join(config.ConfigDir(), "update-pending.json")
}

func writePending(to, stage string) {
	p := pendingUpdate{From: config.Version, To: to, Stage: stage, At: time.Now().Format(time.RFC3339)}
	b, _ := json.Marshal(p)
	_ = os.MkdirAll(filepath.Dir(pendingPath()), 0o700)
	_ = os.WriteFile(pendingPath(), b, 0o600)
}

func clearPending() { _ = os.Remove(pendingPath()) }

func readPending() (pendingUpdate, bool) {
	b, err := os.ReadFile(pendingPath())
	if err != nil {
		return pendingUpdate{}, false
	}
	var p pendingUpdate
	if json.Unmarshal(b, &p) != nil || p.To == "" {
		return pendingUpdate{}, false
	}
	return p, true
}

// ConfirmPendingUpdate is called by main once the server is up.
// Returns a one-time user note: "updated" when this process IS the
// new version, a specific failure note when the old version is
// still running after an attempted install, "" otherwise. The
// marker is always cleared here so nothing loops.
func ConfirmPendingUpdate() string {
	p, ok := readPending()
	if !ok {
		return ""
	}
	clearPending()
	if CompareVersions(config.Version, p.To) >= 0 {
		log.Printf("updater: pending update confirmed, now v%s", config.Version)
		return "updated:v" + config.Version
	}
	id := newUpdateErrorID(p.Stage, 0)
	log.Printf("updater: %s pending update to v%s did not install (still v%s, stage %s); cleared, previous version keeps running",
		id, p.To, config.Version, p.Stage)
	return fmt.Sprintf("failed:%s:Update to v%s did not install (stage: %s). You are still on v%s — nothing was changed. [%s]",
		id, p.To, p.Stage, config.Version, id)
}

func newUpdateErrorID(stage string, status int) string {
	var b [2]byte
	_, _ = rand.Read(b[:])
	sfx := strings.ToUpper(hex.EncodeToString(b[:]))
	if status > 0 {
		return fmt.Sprintf("UPD-%d-%s", status, sfx)
	}
	return "UPD-" + sfx
}

var (
	updSecretRe = regexp.MustCompile(`(?i)(sk-[a-z0-9_-]{8,}|bearer\s+\S+|token\s*[:=]\s*\S+)`)
	updHomeRe   = regexp.MustCompile(`(?i)([a-z]:\\users\\)[^\\/\s]+|(/home/|/users/)[^/\s]+`)
	updURLRe    = regexp.MustCompile(`https?://\S+`)
)

// sanitizeUpdateReason keeps the specific reason but strips URLs,
// username paths and secret-like text before it reaches the UI/log.
func sanitizeUpdateReason(s string) string {
	s = updSecretRe.ReplaceAllString(s, "[hidden]")
	s = updURLRe.ReplaceAllString(s, "[link hidden]")
	s = updHomeRe.ReplaceAllString(s, "$1[hidden]")
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}

// stageReasonBN is the simple Bangla reason per failing stage.
func stageReasonBN(stage string) string {
	switch stage {
	case "check":
		return "আপডেট খুঁজতে সমস্যা হয়েছে"
	case "download":
		return "আপডেট ডাউনলোড হয়নি"
	case "verify":
		return "আপডেট যাচাই হয়নি, তাই বসানো হয়নি"
	case "disk":
		return "জায়গা কম, আপডেট বসানো হয়নি"
	case "install":
		return "আপডেট বসানো যায়নি, আগের সংস্করণই চলছে"
	case "restart":
		return "নতুন সংস্করণ চালু হয়নি, আগের সংস্করণই চলছে"
	case "cancelled":
		return "আপডেট বাতিল করা হয়েছে"
	default:
		return "আপডেট হয়নি"
	}
}

// Max update attempts per target version (Arena): after 3 failures
// for the same version, stop offering the loop; a newer version
// resets the count.
type updateAttempts struct {
	Version string `json:"version"`
	Count   int    `json:"count"`
}

func attemptsPath() string {
	if pendingPathForTest != "" {
		return pendingPathForTest + ".attempts"
	}
	return filepath.Join(config.ConfigDir(), "update-attempts.json")
}

func recordUpdateFailure(version string) int {
	var a updateAttempts
	if b, err := os.ReadFile(attemptsPath()); err == nil {
		_ = json.Unmarshal(b, &a)
	}
	if a.Version != version {
		a = updateAttempts{Version: version}
	}
	a.Count++
	b, _ := json.Marshal(a)
	_ = os.MkdirAll(filepath.Dir(attemptsPath()), 0o700)
	_ = os.WriteFile(attemptsPath(), b, 0o600)
	return a.Count
}

func updateFailureCount(version string) int {
	var a updateAttempts
	if b, err := os.ReadFile(attemptsPath()); err == nil {
		_ = json.Unmarshal(b, &a)
	}
	if a.Version != version {
		return 0
	}
	return a.Count
}
