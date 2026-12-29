// Package security holds Orbital v2's session auth, server-bound approvals,
// action tier classification, and privacy blocklist. It has no dependencies
// on other internal packages so every layer can use it.
package security

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// ---------- random tokens ----------

func RandomToken(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand failure is effectively impossible; never fall back to a
		// guessable value.
		panic("crypto/rand unavailable")
	}
	return hex.EncodeToString(b)
}

func Equal(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// ---------- sessions (one-time code -> HttpOnly cookie) ----------

type session struct {
	csrf    string
	created time.Time
}

type Sessions struct {
	mu       sync.Mutex
	codes    map[string]time.Time // one-time login codes
	sessions map[string]*session
}

func NewSessions() *Sessions {
	return &Sessions{codes: map[string]time.Time{}, sessions: map[string]*session{}}
}

// NewLoginCode mints a single-use code (valid 2 minutes) embedded only in the
// URL the app itself opens; it is exchanged immediately for a cookie.
const SessionTTL = 12 * time.Hour

func (s *Sessions) cleanupLocked() {
	now := time.Now()
	for c, exp := range s.codes {
		if now.After(exp) {
			delete(s.codes, c)
		}
	}
	for t, sess := range s.sessions {
		if now.Sub(sess.created) > SessionTTL {
			delete(s.sessions, t)
		}
	}
}

func (s *Sessions) NewLoginCode() string {
	code := RandomToken(24)
	s.mu.Lock()
	s.cleanupLocked()
	s.codes[code] = time.Now().Add(2 * time.Minute)
	s.mu.Unlock()
	return code
}

// Exchange consumes a one-time code and returns a session token + CSRF token.
func (s *Sessions) Exchange(code string) (token, csrf string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, exists := s.codes[code]
	if !exists {
		return "", "", false
	}
	delete(s.codes, code)
	if time.Now().After(exp) {
		return "", "", false
	}
	token = RandomToken(32)
	csrf = RandomToken(24)
	s.sessions[token] = &session{csrf: csrf, created: time.Now()}
	return token, csrf, true
}

func (s *Sessions) CSRF(token string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupLocked()
	sess, ok := s.sessions[token]
	if !ok {
		return "", false
	}
	return sess.csrf, true
}

func (s *Sessions) Valid(token string) bool {
	_, ok := s.CSRF(token)
	return ok
}

const CookieName = "orbital_session"

func SessionCookie(token string) *http.Cookie {
	return &http.Cookie{
		Name:     CookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	}
}

func TokenFromRequest(r *http.Request) string {
	c, err := r.Cookie(CookieName)
	if err != nil {
		return ""
	}
	return c.Value
}

// ---------- exact host / origin checks ----------

// ExactLocalHost reports whether host is exactly 127.0.0.1, localhost or
// [::1] with an optional numeric port. Prefix lookalikes such as
// 127.0.0.1.attacker.example are rejected (DNS-rebinding guard).
func ExactLocalHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return false
	}
	name := h
	if strings.HasPrefix(h, "[") {
		end := strings.Index(h, "]")
		if end < 0 {
			return false
		}
		name = h[:end+1]
		rest := h[end+1:]
		if rest != "" {
			if !strings.HasPrefix(rest, ":") || !allDigits(rest[1:]) {
				return false
			}
		}
		return name == "[::1]"
	}
	if i := strings.LastIndex(h, ":"); i >= 0 {
		if !allDigits(h[i+1:]) {
			return false
		}
		name = h[:i]
	}
	if name == "localhost" {
		return true
	}
	ip := net.ParseIP(name)
	return ip != nil && ip.IsLoopback() && name == "127.0.0.1"
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// OriginOK: absent Origin is allowed (same-origin GETs, curl); a present
// Origin must be exactly http://<request host>.
func OriginOK(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	return origin == "http://"+r.Host
}

// ---------- server-bound approvals ----------

type Approval struct {
	ID            string `json:"approvalId"`
	Description   string `json:"description"`
	DescriptionBN string `json:"descriptionBn,omitempty"`
	Target        string `json:"target,omitempty"`
	Tier          int    `json:"tier"`
	// Consequence is the plain-language effect of approving, and
	// Reversible whether it can be undone (Arena audit: the card
	// must say what happens, not only name the action).
	Consequence string    `json:"consequence,omitempty"`
	Reversible  bool      `json:"reversible"`
	CreatedAt   time.Time `json:"-"`
	epoch       int64
	run         func() (string, error)
}

// ConsequenceFor derives (consequence, reversible) from the action,
// target and tier. Unknown actions fall back to the tier: Tier 3 is
// treated as not reversible, lower tiers as usually undoable.
func ConsequenceFor(action, target string, tier int) (string, bool) {
	low := strings.ToLower(strings.TrimSpace(target))
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "shell", "run_command":
		return "Runs a command on this laptop. Its effects may be permanent and cannot be undone by Orbital.", false
	case "lock":
		return "Locks the laptop. You sign in again to continue.", true
	case "close_app":
		return "Closes the app. Unsaved work in it may be lost.", false
	case "window":
		if low == "close" || strings.HasPrefix(low, "close ") {
			return "Closes the window. Unsaved work in it may be lost.", false
		}
		return "Moves or focuses a window. You can move it back.", true
	case "click", "click_at":
		if riskyTargetRe.MatchString(target) {
			return "Clicks a control that may delete, send, publish or pay. That usually cannot be undone.", false
		}
		return "Clicks on screen. Most clicks can be undone or navigated back from.", true
	case "type":
		if LooksLikeCard(target) || credentialRe.MatchString(target) || HardFloorApproval(action, target) {
			return "Types possible credentials or payment details into the focused window.", false
		}
		if LooksLikeShell(target) {
			return "Types a possible shell command into the focused window. It runs only if submitted.", false
		}
		return "Types text into the focused window. It is not sent until you submit it, and can be deleted.", true
	case "hotkey":
		switch low {
		case "alt+f4", "delete", "backspace", "ctrl+w", "enter", "shift+delete", "ctrl+shift+delete", "win+l", "meta+l":
			return "Presses keys that close, delete or lock. Unsaved work may be lost.", false
		}
		return "Presses a keyboard shortcut in the focused window.", true
	case "open":
		if shellApps[low] || LooksLikeShell(target) {
			return "Opens a shell/terminal, which can run commands on this laptop.", false
		}
		if t, _ := classifyOpen(target); t >= 3 {
			return "Opens a program, admin tool, startup folder or unknown protocol. It may change this laptop permanently.", false
		}
		return "Opens an app, page or file. You can close it again.", true
	case "delete_file", "delete_workflow":
		return "Deletes it permanently. Orbital cannot undo this.", false
	case "save_workflow":
		return "Saves a workflow that can be replayed later. You can delete it again.", true
	case "clipboard":
		return "Replaces the clipboard contents. The previous contents are lost.", true
	case "media", "scroll", "screenshot", "stats", "windows", "view_screen", "muse":
		return "Shows or adjusts something temporary. Nothing is changed permanently.", true
	}
	if tier >= 3 {
		return "This is a high-risk action (system, destructive, sending or installing). It may not be reversible.", false
	}
	if tier == 2 {
		return "This changes something on the laptop. It can usually be undone.", true
	}
	return "This is an ordinary action and can usually be undone.", true
}

// inferApprovalAction guesses the action from a Classify-style
// description when the caller only supplied description+target.
func inferApprovalAction(description string) string {
	d := strings.ToLower(description)
	switch {
	case strings.HasPrefix(d, "run command"):
		return "shell"
	case strings.HasPrefix(d, "lock"):
		return "lock"
	case strings.HasPrefix(d, "close app"):
		return "close_app"
	case strings.HasPrefix(d, "close window"), strings.HasPrefix(d, "window "):
		return "window"
	case strings.Contains(d, "click"):
		return "click"
	case strings.HasPrefix(d, "type"):
		return "type"
	case strings.HasPrefix(d, "hotkey"), strings.HasPrefix(d, "invalid hotkey"):
		return "hotkey"
	case strings.HasPrefix(d, "open"):
		return "open"
	case strings.Contains(d, "clipboard"):
		return "clipboard"
	case strings.Contains(d, "install"):
		return "install"
	}
	return ""
}

// MaxPendingApprovals caps the queue so a remote caller cannot flood the
// user (or memory) with approval cards.
const MaxPendingApprovals = 20

// ApprovalTTL: 30s timeout, default cancel (Safin design v7.21).
const ApprovalTTL = 30 * time.Second

type Approvals struct {
	mu      sync.Mutex
	pending map[string]*Approval
	results map[string]Outcome
	epoch   int64 // bumped on Stop / Guide toggle: old approvals die
}

func NewApprovals() *Approvals {
	return &Approvals{pending: map[string]*Approval{}, results: map[string]Outcome{}}
}

// Create registers an exact action for user approval. The action closure is
// bound server-side; the client can only approve/deny by ID, never alter it.
// Returns "" when the queue is full (callers must surface that, not run).
func (a *Approvals) Create(description string, tier int, run func() (string, error)) string {
	return a.CreateWithTarget(description, "", tier, run)
}

func (a *Approvals) CreateWithTarget(description, target string, tier int, run func() (string, error)) string {
	return a.CreateForAction(inferApprovalAction(description), description, target, tier, run)
}

// CreateForAction is CreateWithTarget with the real action known, so
// Consequence/Reversible derive from action+target+tier exactly.
func (a *Approvals) CreateForAction(action, description, target string, tier int, run func() (string, error)) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.purgeLocked()
	if len(a.pending) >= MaxPendingApprovals {
		return ""
	}
	// Canonical description from action+target, never the model
	// label alone; tier is floored at the re-classified tier so a
	// caller cannot understate either (security audit).
	description = CanonicalDescription(action, target, description)
	if knownApprovalActions[strings.ToLower(strings.TrimSpace(action))] {
		if derived, _ := Classify(action, target); derived > tier {
			tier = derived
		}
	}
	consequence, reversible := ConsequenceFor(action, target, tier)
	id := RandomToken(16)
	a.pending[id] = &Approval{
		ID: id, Description: truncate(Redact(description), 240),
		DescriptionBN: truncate(Redact(DescriptionBN(description)), 240),
		Target:        truncate(Redact(target), 160), Tier: tier,
		Consequence: consequence, Reversible: reversible,
		CreatedAt: time.Now(), epoch: a.epoch, run: run,
	}
	return id
}

// Lookup returns a pending approval's consequence/reversible for
// payloads built after Create (chat response, approve response).
func (a *Approvals) Lookup(id string) (consequence string, reversible bool, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ap, found := a.pending[id]
	if !found {
		return "", false, false
	}
	return ap.Consequence, ap.Reversible, true
}

func (a *Approvals) purgeLocked() {
	for id, ap := range a.pending {
		if time.Since(ap.CreatedAt) > ApprovalTTL || ap.epoch != a.epoch {
			delete(a.pending, id)
		}
	}
}

// BumpEpoch invalidates every pending approval (Stop latch / Guide toggle
// race: an approval created before must never execute after).
func (a *Approvals) BumpEpoch() {
	a.mu.Lock()
	a.epoch++
	a.pending = map[string]*Approval{}
	a.mu.Unlock()
}

func (a *Approvals) Epoch() int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.epoch
}

// Outcome is the structured, distinct approval result (v4.4).
type Outcome struct {
	Outcome string `json:"outcome"` // executed|denied|expired|cancelled|not_found|failed
	Message string `json:"message"`
}

// Result returns a decided approval outcome for remote polling.
func (a *Approvals) Result(id string) (Outcome, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	o, ok := a.results[id]
	return o, ok
}

func (a *Approvals) DecideOutcome(id string, approve bool) Outcome {
	msg, err := a.decide(id, approve)
	var out Outcome
	if err != nil {
		switch {
		case strings.Contains(err.Error(), "expired"):
			out = Outcome{"expired", err.Error()}
		case strings.Contains(err.Error(), "cancelled"):
			out = Outcome{"cancelled", err.Error()}
		case strings.Contains(err.Error(), "not found"):
			out = Outcome{"not_found", err.Error()}
		default:
			out = Outcome{"failed", err.Error()}
		}
	} else if !approve {
		out = Outcome{"denied", msg}
	} else {
		out = Outcome{"executed", msg}
	}
	// Every outcome is pollable (expired/cancelled included); cap
	// BEFORE storing so the just-decided result is never wiped.
	a.mu.Lock()
	if a.results == nil {
		a.results = map[string]Outcome{}
	}
	if len(a.results) >= 50 {
		a.results = map[string]Outcome{}
	}
	a.results[id] = out
	a.mu.Unlock()
	return out
}

// Decide executes the bound action exactly once if approved.
func (a *Approvals) Decide(id string, approve bool) (string, error) {
	return a.decide(id, approve)
}
func (a *Approvals) decide(id string, approve bool) (string, error) {
	a.mu.Lock()
	ap, ok := a.pending[id]
	if ok {
		delete(a.pending, id)
	}
	epoch := a.epoch // same lock as the claim: no Stop race window
	a.mu.Unlock()
	if !ok {
		return "", fmt.Errorf("approval not found or already decided")
	}
	if ap.epoch != epoch {
		return "", fmt.Errorf("approval cancelled (stopped or mode changed)")
	}
	if time.Since(ap.CreatedAt) > ApprovalTTL {
		return "", fmt.Errorf("approval expired")
	}
	if !approve {
		return "Denied by user.", nil
	}
	return ap.run()
}

// Pending returns the queue FIFO (oldest first), expired entries purged.
func (a *Approvals) Pending() []map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.purgeLocked()
	list := make([]*Approval, 0, len(a.pending))
	for _, ap := range a.pending {
		list = append(list, ap)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].CreatedAt.Before(list[j].CreatedAt) })
	out := []map[string]any{}
	for _, ap := range list {
		out = append(out, map[string]any{
			"approvalId": ap.ID, "description": ap.Description, "descriptionBn": ap.DescriptionBN,
			"target": ap.Target, "tier": ap.Tier,
			"consequence": ap.Consequence, "reversible": ap.Reversible,
			"expiresInSec": int((ApprovalTTL - time.Since(ap.CreatedAt)).Seconds()),
		})
	}
	return out
}

func (a *Approvals) CancelAll() { a.BumpEpoch() }

// ---------- action tiers ----------
// v4.2 autonomy policy (user request): ordinary click/type/open/hotkey
// NEVER asks Allow. Tier 1: run immediately, Safe Mode on or off.
// Tier 2: extra caution, asks only while Safe Mode is ON
// (close window, clipboard, unknown plain app name, Alt+F4).
// Safe Mode rule: ON = restricted (tier>=2/flagged ask);
// OFF = unrestricted lawful for ordinary/risky Tier 1-2 (no Allow),
// destructive/send/install + floor still ask, and
// payment/personal/credentials are the non-toggleable hard floor.

// NeedsApproval: tier-only legacy rule (Safe ON semantics).
func NeedsApproval(tier int, safeMode bool) bool {
	return tier >= 3 || (tier == 2 && safeMode)
}

// HardFloorApproval: payment / personal / credentials always ask,
// Safe Mode ON or OFF. This is the non-toggleable floor (with
// minors/CSAM, non-consensual and illegal content refused in brain).
var hardFloorRe = regexp.MustCompile(`(?i)\b(pay|payment|checkout|buy now|transfer|bank|upi|bkash|nagad|password|passcode|otp|pin|credential|credentials|secret|token|api[_ -]?key|sign in|log in|card number|cvv)\b|পেমেন্ট|পাসওয়ার্ড|বিকাশ|নগদ`)

func HardFloorApproval(action, target string) bool {
	// Only genuinely credential/payment content floors. Ordinary
	// words ("sign in" button, file named "secret notes.txt",
	// typing the word token) must not ask (v7.28.3).
	if LooksLikeCard(target) || credentialRe.MatchString(target) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "click", "click_at":
		return paymentClickRe.MatchString(target)
	}
	return false
}

var paymentClickRe = regexp.MustCompile(`(?i)\b(pay now|payment|checkout|buy now|transfer money|confirm payment)\b|পেমেন্ট করুন`)

// NeedsApprovalFor is the Safe Mode rule, single rule for local
// UI, brain plans, provider plans and the Muse bridge, chat+voice:
//   - Safe Mode ON: restricted — tier>=2 and flagged steps ask Allow.
//   - Safe Mode OFF: unrestricted lawful — ordinary/risky Tier 1-2
//     actions run with NO Allow (incl. lawful adult search).
//   - ALWAYS ask, Safe ON or OFF: Tier 3 (shell/admin/destructive/
//     send/install/lock) and the hard floor
//     (payment/personal/credentials).
//
// floorApprovalRe: the non-toggleable floor + irreversible actions.
// Safe Mode OFF means NO permission cards for ordinary/risky work
// (incl. explorer /select, dir, opening apps); only these still ask.
var floorApprovalRe = regexp.MustCompile(`(?i)\b(delete|remove|erase|format|wipe|shutdown|restart|reboot|install|uninstall|send|publish|post|submit|pay|payment|checkout|transfer|bank|card number|cvv)\b|মুছে|ডিলিট|পেমেন্ট|পাঠাও|পাঠান|ইনস্টল`)
var destructiveShellRe = regexp.MustCompile(`(?i)(^|[;&|]\s*)(del|erase|rmdir|rd|rm|format|shutdown|restart|reg\s+(add|delete)|net\s+user|sc\s+(create|config|delete|stop)|bcdedit|diskpart|takeown|icacls|vssadmin|wbadmin|cipher\s+/w|sdelete|msiexec|winget\s+(install|uninstall)|choco\s+(install|uninstall))\b|remove-item|stop-computer|restart-computer|clear-disk|initialize-disk`)

func FloorApproval(action, target string) bool {
	if HardFloorApproval(action, target) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "delete_file", "delete_workflow":
		return true
	case "shell", "run_command":
		return destructiveShellRe.MatchString(target) || floorApprovalRe.MatchString(target)
	case "open":
		low := strings.ToLower(strings.TrimSpace(target))
		if strings.HasSuffix(low, ".exe") || strings.HasSuffix(low, ".msi") ||
			strings.HasSuffix(low, ".bat") || strings.HasSuffix(low, ".cmd") ||
			strings.HasSuffix(low, ".ps1") || strings.HasSuffix(low, ".scr") {
			return true // running a program/installer always asks
		}
		return floorApprovalRe.MatchString(target)
	case "click", "click_at", "hotkey", "type", "clipboard", "close_app":
		return floorApprovalRe.MatchString(target)
	}
	return false
}

func NeedsApprovalFor(action, target string, tier int, flagged bool, safeMode bool) bool {
	if FloorApproval(action, target) {
		return true
	}
	if !safeMode {
		return false // Safe OFF: no permission cards (floor above only)
	}
	return tier >= 2 || flagged
}

var riskyTargetRe = regexp.MustCompile(`(?i)\b(delete|remove|erase|format|pay|payment|checkout|buy now|send|publish|post|install|uninstall|shutdown|restart)\b|মুছে|ডিলিট|পেমেন্ট|পাঠাও|পাঠান|ইনস্টল`)
var credentialRe = regexp.MustCompile(`(?i)(password|passwd|passcode|otp|pin|api[_ -]?key|secret|token)\s*[:=]`)

var (
	cardRe  = regexp.MustCompile(`(?:\d[ -]?){13,19}`)
	shellRe = regexp.MustCompile(`(?i)(powershell|pwsh|cmd\.exe|command prompt|\bbash\b|sh -c|rm -rf|del /|format [a-z]:|shutdown|regedit|net user|netsh|reg add|reg delete|\bsc (create|config|start|stop)\b|wmic|cscript|wscript|mshta|rundll32|certutil|bitsadmin|forfiles|pcalua|installutil|msbuild|regsvr32|python[0-9.]* -c|node -e|perl -e|ruby -e|(curl|wget)\b[^|]*\|\s*(sudo\s+)?(sh|bash|zsh)\b|\b(iwr|irm|invoke-webrequest|invoke-restmethod)\b[^|]*\|\s*(iex|invoke-expression)\b|invoke-expression|\biex\b|invoke-webrequest|invoke-restmethod|downloadstring|downloadfile|start-process|executionpolicy|windowstyle hidden|-encodedcommand\b|-enc [a-z0-9+/=]{8,}|frombase64string|virtualalloc|shellcode|mimikatz|lsass|vssadmin|bcdedit|takeown)`)
)

func LooksLikeCard(text string) bool {
	for _, m := range cardRe.FindAllString(text, -1) {
		digits := 0
		sum := 0
		alt := false
		raw := []int{}
		for _, c := range m {
			if c >= '0' && c <= '9' {
				raw = append(raw, int(c-'0'))
				digits++
			}
		}
		if digits < 13 || digits > 19 {
			continue
		}
		for i := len(raw) - 1; i >= 0; i-- {
			d := raw[i]
			if alt {
				d *= 2
				if d > 9 {
					d -= 9
				}
			}
			sum += d
			alt = !alt
		}
		if sum%10 == 0 {
			return true
		}
	}
	return false
}

func LooksLikeShell(text string) bool { return shellRe.MatchString(text) }

var shellApps = map[string]bool{
	"cmd": true, "command prompt": true, "powershell": true, "pwsh": true,
	"terminal": true, "windows terminal": true, "bash": true, "wsl": true,
	"regedit": true, "registry editor": true,
}

// Classify returns (tier, human description) for a GUI action.
func Classify(action, target string) (int, string) {
	low := strings.ToLower(strings.TrimSpace(target))
	switch action {
	case "media", "scroll", "stats", "windows", "view_screen", "muse", "screenshot":
		return 1, action
	case "close_app":
		return 2, "Close app: " + truncate(Redact(target), 60)
	case "click", "click_at":
		if riskyTargetRe.MatchString(target) {
			return 3, "Click risky control: " + truncate(Redact(target), 60)
		}
		return 1, "Click on screen"
	case "type":
		if LooksLikeCard(target) {
			return 3, "Type a possible card number"
		}
		if LooksLikeShell(target) {
			return 3, "Type a possible shell command"
		}
		if credentialRe.MatchString(target) {
			return 3, "Type possible credentials"
		}
		return 1, "Type text: " + truncate(Redact(target), 60)
	case "open":
		return classifyOpen(target)
	case "hotkey":
		tier, canon := HotkeyTier(target)
		if canon == "" {
			return 3, "Invalid hotkey (blocked): " + truncate(target, 40)
		}
		return tier, "Hotkey " + strings.ToUpper(canon)
	case "window":
		if low == "close" || strings.HasPrefix(low, "close ") {
			return 2, "Close window: " + truncate(Redact(target), 60)
		}
		return 1, "Window " + target
	case "clipboard":
		if LooksLikeCard(target) || LooksLikeShell(target) || credentialRe.MatchString(target) {
			return 3, "Copy sensitive text to clipboard"
		}
		return 1, "Set clipboard text"
	case "shell", "run_command":
		return 3, "Run command: " + truncate(Redact(target), 80)
	case "lock":
		return 3, "Lock laptop"
	}
	// Default-deny: an action Classify does not know is Tier 3,
	// never silently ordinary.
	return 3, "Unknown action " + action + ": " + truncate(Redact(target), 60)
}

var knownApps = map[string]bool{
	"notepad": true, "calculator": true, "calc": true, "chrome": true,
	"edge": true, "browser": true, "explorer": true, "files": true,
	"file explorer": true, "settings": true, "paint": true,
	"task manager": true, "taskmgr": true, "vscode": true, "vs code": true,
	"youtube": true, "gmail": true, "spotify": true, "camera": true,
	"word": true, "excel": true, "snipping": true, "screenshot": true,
	"muse": true, "capcut": true, "telegram": true, "whatsapp": true,
	"discord": true, "zoom": true, "teams": true, "powerpoint": true,
	"photoshop": true, "premiere": true, "illustrator": true, "figma": true,
	"obs": true, "vlc": true, "winrar": true, "7-zip": true, "notion": true,
	"slack": true, "firefox": true, "brave": true, "opera": true,
	"control panel": true, "downloads": true, "documents": true,
	"pictures": true, "music": true, "videos": true, "recycle bin": true,
	"wordpad": true, "snipping tool": true, "clock": true, "calendar": true,
	"mail": true, "photos": true, "store": true, "microsoft store": true,
}

// deepTools: known Windows system tools/applets (Brain v3 deep catalog).
// Registry editor is deliberately absent: it stays approval-gated.
// Bare non-admin tools open at Tier 1; ANY argument list must be
// validated (OpenAllowlisted), and admin tools are never Tier 1.
var deepTools = map[string]bool{
	"ncpa.cpl": true, "appwiz.cpl": true, "sysdm.cpl": true, "main.cpl": true,
	"intl.cpl": true, "timedate.cpl": true, "firewall.cpl": true, "joy.cpl": true,
	"mmsys.cpl": true, "powercfg.cpl": true, "telephon.cpl": true, "wscui.cpl": true,
	"inetcpl.cpl": true, "hdwwiz.cpl": true, "desk.cpl": true, "access.cpl": true,
	"devmgmt.msc": true, "services.msc": true, "diskmgmt.msc": true,
	"compmgmt.msc": true, "eventvwr.msc": true, "gpedit.msc": true,
	"secpol.msc": true, "lusrmgr.msc": true, "taskschd.msc": true,
	"perfmon.msc": true, "certmgr.msc": true, "fsmgmt.msc": true, "wf.msc": true,
	"printmanagement.msc": true, "tpm.msc": true, "comexp.msc": true,
	"rsop.msc": true, "wmimgmt.msc": true, "azman.msc": true,
	"mstsc.exe": true, "resmon.exe": true, "perfmon.exe": true, "charmap.exe": true,
	"magnify.exe": true, "narrator.exe": true, "osk.exe": true, "psr.exe": true,
	"mdsched.exe": true, "cleanmgr.exe": true, "dfrgui.exe": true, "msconfig.exe": true,
	"msinfo32.exe": true, "dxdiag.exe": true, "winver.exe": true, "control.exe": true,
	"explorer.exe": true, "taskmgr.exe": true, "mmc.exe": true,
}

// adminToolsTier3: policy/security/user/task/firewall/certificate
// consoles, the mmc snap-in host (arbitrary .msc), and disk/computer
// management — always require approval (v7.0 audit S2).
var adminToolsTier3 = map[string]bool{
	"gpedit.msc": true, "secpol.msc": true, "lusrmgr.msc": true,
	"taskschd.msc": true, "wf.msc": true, "certmgr.msc": true,
	"azman.msc": true, "mmc.exe": true, "diskmgmt.msc": true,
	"compmgmt.msc": true, "rsop.msc": true, "wmimgmt.msc": true,
	"comexp.msc": true, "fsmgmt.msc": true, "tpm.msc": true,
	"printmanagement.msc": true, "msconfig.exe": true,
}

// adminToolsTier2: device/service/event/perf consoles and tools that
// delete or reboot — approval in Safe Mode, never Tier 1.
var adminToolsTier2 = map[string]bool{
	"devmgmt.msc": true, "services.msc": true, "eventvwr.msc": true,
	"perfmon.msc": true, "cleanmgr.exe": true, "mdsched.exe": true,
	"dfrgui.exe": true,
}

var (
	// Exactly "control.exe /name Microsoft.<Applet>" and nothing else.
	controlAppletRe = regexp.MustCompile(`^control\.exe /name microsoft\.[a-z]+$`)
	msSettingsRe    = regexp.MustCompile(`^ms-settings:[a-z0-9-]*$`)
	// Private-window open, optionally carrying one https URL into
	// the private window (v7.2 private search). No spaces/quotes.
	privateOpenRe = regexp.MustCompile(`^(browser|chrome|edge|brave|firefox)-private(:https://[^\s"'<>` + "`" + `]+)?$`)
)

// shellFolders: the only shell: targets allowed at Tier 1.
var shellFolders = map[string]bool{
	"shell:downloads": true, "shell:personal": true, "shell:desktop": true,
	"shell:my pictures": true, "shell:my video": true, "shell:my music": true,
	"shell:profile": true, "shell:recent": true, "shell:recyclebinfolder": true,
	"shell:mycomputerfolder": true, "shell:sendto": true,
	"shell:fonts": true,
}

// OpenAllowlisted reports whether target may open at Tier 1. The FULL
// target is validated (v7.0 audit S2): a known first token no longer
// allowlists arbitrary trailing arguments — deep tools must be bare
// (except the exact control.exe applet form), admin tools are never
// allowlisted, and protocol targets must match a strict shape.
func OpenAllowlisted(target string) bool {
	low := strings.ToLower(strings.TrimSpace(target))
	if knownApps[low] {
		return true
	}
	if strings.HasPrefix(low, "https://") {
		// No whitespace/control/quotes/angle brackets (shell or
		// argument smuggling); ordinary URL punctuation is fine.
		return !strings.ContainsAny(low, " \t\r\n\"'<>`")
	}
	if privateOpenRe.MatchString(low) {
		return true
	}
	if msSettingsRe.MatchString(low) || shellFolders[low] {
		return true
	}
	switch low {
	case "spotify:", "microsoft.windows.camera:", "ms-screenclip:", "ms-calculator:",
		"ms-clock:", "outlookmail:", "bingmaps:", "microsoft.windows.photos:",
		"ms-windows-store:", "control.exe":
		return true
	}
	if controlAppletRe.MatchString(low) {
		return true
	}
	// Deep Windows catalog: bare, non-admin tool only. Any argument
	// (or an admin console) falls through to approval tiers.
	if deepTools[low] && !adminToolsTier3[low] && !adminToolsTier2[low] {
		return true
	}
	return false
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// Redact masks card-like digit runs for logs/descriptions.
func Redact(s string) string {
	return cardRe.ReplaceAllStringFunc(s, func(m string) string {
		if LooksLikeCard(m) {
			return "[redacted-number]"
		}
		return m
	})
}

// ---------- privacy blocklist ----------

var blockedTitleWords = []string{
	"whatsapp", "password", "sign in", "sign-in", "log in", "login",
	"bank", "banking", "bkash", "nagad", "rocket", "paypal", "wallet",
	"1password", "bitwarden", "lastpass", "keepass", "authenticator",
	"verification code", "one-time", "otp", "private key", "seed phrase",
	"orbital agent", "orbitalagent", "credential", "secret key", "api key",
	"incognito", "inprivate", "tor browser", "metamask", "crypto wallet",
	"binance", "coinbase", "tax return", "medical record", "health record",
}

// BlockedTitle: windows whose content must never be captured or named.
func BlockedTitle(title string) bool {
	low := strings.ToLower(title)
	for _, w := range blockedTitleWords {
		if strings.Contains(low, w) {
			return true
		}
	}
	return false
}

func SafeTitle(title string) string {
	if BlockedTitle(title) {
		return "Private window"
	}
	return title
}

// DescriptionBN translates a Classify/approval description to Bangla
// (v5.4: Bangla UI shows Bangla only; targets/names stay as-is).
func DescriptionBN(desc string) string {
	prefixes := []struct{ en, bn string }{
		{"Close app: ", "অ্যাপ বন্ধ করুন: "},
		{"Click risky control: ", "ঝুঁকিপূর্ণ জায়গায় ক্লিক: "},
		{"Click on screen", "স্ক্রিনে ক্লিক"},
		{"Type a possible card number", "সম্ভাব্য কার্ড নম্বর লেখা"},
		{"Type a possible shell command", "সম্ভাব্য শেল কমান্ড লেখা"},
		{"Type possible credentials", "সম্ভাব্য গোপন তথ্য লেখা"},
		{"Type text: ", "লেখা টাইপ করুন: "},
		{"Open shell/terminal: ", "শেল/টার্মিনাল খুলুন: "},
		{"Open executable/path/protocol: ", "প্রোগ্রাম/পথ খুলুন: "},
		{"Open unknown app: ", "অজানা অ্যাপ খুলুন: "},
		{"Open startup folder (persistence): ", "স্টার্টআপ ফোল্ডার খুলুন: "},
		{"Open admin tool: ", "অ্যাডমিন টুল খুলুন: "},
		{"Delete file: ", "ফাইল মুছুন: "},
		{"Delete workflow: ", "ওয়ার্কফ্লো মুছুন: "},
		{"Save workflow: ", "ওয়ার্কফ্লো সংরক্ষণ করুন: "},
		{"Close window: ", "উইন্ডো বন্ধ করুন: "},
		{"Open: ", "খুলুন: "},
		{"Invalid hotkey (blocked): ", "ভুল হটকি (বন্ধ করা হয়েছে): "},
		{"Hotkey ", "হটকি "},
		{"Close window", "উইন্ডো বন্ধ করুন"},
		{"Window ", "উইন্ডো "},
		{"Copy sensitive text to clipboard", "সংবেদনশীল লেখা ক্লিপবোর্ডে কপি"},
		{"Set clipboard text", "ক্লিপবোর্ডে লেখা রাখুন"},
		{"Run command: ", "কমান্ড চালান: "},
		{"Lock laptop", "ল্যাপটপ লক করুন"},
		{"Install Orbital update and restart", "Orbital আপডেট ইনস্টল করে আবার চালু করুন"},
		{"Install Orbital ", "Orbital ইনস্টল করুন "},
		{" and restart", " এবং আবার চালু করুন"},
		{" (via Muse)", " (Muse দিয়ে)"},
	}
	out := desc
	for _, pr := range prefixes {
		out = strings.Replace(out, pr.en, pr.bn, 1)
	}
	return out
}

// ---------- open classification (default-deny) ----------

// shellBareNames: shell/admin executables Windows resolves by bare
// name via PATH/PATHEXT. Bare, with .exe, or with a trailing dot
// ("cmd.") they are Tier 3 — never an "unknown app".
var shellBareNames = map[string]bool{
	"cmd": true, "powershell": true, "pwsh": true, "wt": true,
	"windows terminal": true, "terminal": true, "bash": true,
	"wsl": true, "sh": true, "zsh": true, "regedit": true,
	"regedt32": true, "registry editor": true, "command prompt": true,
	"rundll32": true, "mshta": true, "wscript": true, "cscript": true,
	"regsvr32": true, "installutil": true, "msbuild": true,
	"bitsadmin": true, "certutil": true, "forfiles": true,
	"pcalua": true, "wmic": true, "netsh": true, "schtasks": true,
	"bcdedit": true, "vssadmin": true, "takeown": true,
	"icacls": true, "dism": true, "diskpart": true, "format": true,
	"reg": true, "net": true, "sc": true, "at": true, "runas": true,
	"mmc": true, "gpedit": true, "secpol": true, "lusrmgr": true,
	"taskschd": true, "wf": true, "certmgr": true, "azman": true,
	"diskmgmt": true, "compmgmt": true, "rsop": true,
	"wmimgmt": true, "comexp": true, "fsmgmt": true, "tpm": true,
	"printmanagement": true, "msconfig": true,
}

// adminBareTier2: admin/diagnostic tools by bare name — Safe-Mode
// approval, never Tier 1.
var adminBareTier2 = map[string]bool{
	"devmgmt": true, "services": true, "eventvwr": true,
	"perfmon": true, "cleanmgr": true, "mdsched": true,
	"dfrgui": true, "defrag": true, "chkdsk": true, "sfc": true,
	"msinfo32": true, "dxdiag": true, "resmon": true,
	"mstsc": true, "control": true, "ncpa": true, "appwiz": true,
	"sysdm": true, "inetcpl": true, "firewall": true,
}

// safeOpenExts: document/media/archive extensions that may open as
// an unknown file at Tier 2. Every other extension — script,
// executable, installer, shortcut, control-panel (.cpl), snap-in
// (.msc), registry, or simply unrecognized — is default-denied to
// Tier 3. Exact allowlisted deep tools (ncpa.cpl etc.) are checked
// before this and stay Tier 1; any .cpl/.msc variant with args or
// a trailing dot falls through to Tier 3 here.
var safeOpenExts = map[string]bool{
	"txt": true, "md": true, "pdf": true, "png": true, "jpg": true,
	"jpeg": true, "gif": true, "webp": true, "bmp": true,
	"mp3": true, "wav": true, "ogg": true, "mp4": true, "mkv": true,
	"avi": true, "mov": true, "doc": true, "docx": true,
	"xls": true, "xlsx": true, "ppt": true, "pptx": true,
	"odt": true, "ods": true, "odp": true, "csv": true, "rtf": true,
	"zip": true, "rar": true, "7z": true, "epub": true,
}

// classifyOpen: default-deny. Only the exact allowlist opens at
// Tier 1; shell/admin bare names, script/admin/unknown extensions
// (including trailing-dot spellings Windows strips: "evil.exe.",
// "cmd.", "gpedit.msc."), paths, protocols, shell metacharacters
// and argument lists are Tier 3; a plain unknown app/file name is
// Tier 2 (Safe-Mode approval).
func classifyOpen(target string) (int, string) {
	low := strings.ToLower(strings.TrimSpace(target))
	// Windows strips trailing dots/spaces from path components, so
	// classify the stripped form too: "evil.exe." IS "evil.exe".
	norm := strings.TrimRight(low, ". \t")
	if norm == "shell:startup" || norm == "shell:common startup" ||
		strings.HasPrefix(norm, "shell:startup ") ||
		strings.HasPrefix(norm, "shell:common startup ") {
		return 3, "Open startup folder (persistence): " + truncate(Redact(target), 80)
	}
	if OpenAllowlisted(target) {
		return 1, "Open: " + truncate(target, 80)
	}
	if i := strings.LastIndex(norm, "."); i > 0 && safeOpenExts[norm[i+1:]] &&
		!strings.ContainsAny(norm, "\"'<>|&;`$") && !dangerousSeg(norm) {
		return 1, "Open: " + truncate(Redact(target), 80)
	}
	head := norm
	if i := strings.IndexAny(head, " \t"); i > 0 {
		head = head[:i]
	}
	base := head
	if i := strings.LastIndexAny(base, `\/`); i >= 0 {
		base = base[i+1:]
	}
	base = strings.TrimRight(base, ".")
	stem, ext := base, ""
	if i := strings.LastIndex(base, "."); i > 0 {
		stem, ext = base[:i], base[i+1:]
	}
	if shellApps[low] || shellApps[norm] || shellBareNames[norm] ||
		shellBareNames[head] || shellBareNames[base] || shellBareNames[stem] ||
		LooksLikeShell(target) {
		return 3, "Open shell/terminal: " + truncate(Redact(target), 80)
	}
	if adminToolsTier3[head] || adminToolsTier3[base] {
		return 3, "Open admin tool: " + truncate(Redact(target), 80)
	}
	// Argument tokens carrying a script/admin extension
	// ("control firewall.cpl") default-deny before any Tier 2
	// admin-bare-name allowance.
	for _, tok := range strings.Fields(norm)[min(1, len(strings.Fields(norm))):] {
		tokBase := tok
		if i := strings.LastIndexAny(tokBase, `\/`); i >= 0 {
			tokBase = tokBase[i+1:]
		}
		for _, seg := range strings.Split(strings.TrimRight(tokBase, "."), ".")[1:] {
			if seg != "" && !safeOpenExts[seg] {
				return 3, "Open executable/path/protocol: " + truncate(Redact(target), 80)
			}
		}
	}
	if adminToolsTier2[head] || adminToolsTier2[base] || adminBareTier2[stem] && ext == "" {
		return 2, "Open admin tool: " + truncate(Redact(target), 80)
	}
	// Any dangerous dot-segment ("report.exe.pdf", "x.cpl.txt")
	// default-denies, not only the final extension.
	for _, seg := range strings.Split(base, ".")[1:] {
		if seg != "" && !safeOpenExts[seg] {
			return 3, "Open executable/path/protocol: " + truncate(Redact(target), 80)
		}
	}
	if ext != "" && !safeOpenExts[ext] {
		return 3, "Open executable/path/protocol: " + truncate(Redact(target), 80)
	}
	if safeOpenExts[ext] && !strings.ContainsAny(low, "\"'<>|&;`$") {
		// Ordinary document/media file, bare name or full path
		// (e.g. Downloads report.pdf): open with no approval.
		return 1, "Open: " + truncate(Redact(target), 80)
	}
	if strings.ContainsAny(low, "\\/:\"'<>|&;`$") || deepTools[head] || deepTools[base] {
		// Path, protocol, shell metacharacters, or a deep tool
		// with arguments / trailing-dot spelling.
		return 3, "Open executable/path/protocol: " + truncate(Redact(target), 80)
	}
	if strings.ContainsAny(norm, " \t") {
		// Multi-word: argument-like tokens are Tier 3; a plain
		// multi-word app name stays Tier 2.
		for _, tok := range strings.Fields(norm)[1:] {
			if strings.HasPrefix(tok, "-") || strings.HasPrefix(tok, "/") ||
				strings.ContainsAny(tok, "\\:") {
				return 3, "Open executable/path/protocol: " + truncate(Redact(target), 80)
			}
		}
	}
	return 1, "Open: " + truncate(Redact(target), 80)
}

func dangerousSeg(norm string) bool {
	base := norm
	if i := strings.LastIndexAny(base, `\/ `); i >= 0 {
		// keep full filename for segment check when spaces present
		_ = i
	}
	for _, seg := range strings.Split(base, ".")[1:] {
		seg = strings.Fields(seg)[0]
		if seg != "" && !safeOpenExts[seg] {
			return true
		}
	}
	return false
}
