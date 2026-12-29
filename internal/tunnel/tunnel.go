// Package tunnel provides an optional Cloudflare quick tunnel
// (cloudflared tunnel --url http://127.0.0.1:PORT) so the local Orbital
// bridge can be reached remotely.
//
// The pinned cloudflared binary (2026.12.2, Apache-2.0) is downloaded only
// with explicit user consent and verified by SHA-256 before it is ever
// run; verification is fail-closed. Status never contains the public
// tunnel address or any token — the address is available only through
// PublicURL for internal use (e.g. building a pairing payload).
package tunnel

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Component identity, safe to show in the UI.
const (
	ComponentName    = "cloudflared"
	ComponentVersion = "2026.12.2"
	ComponentLicense = "Apache-2.0"
	// SizeMBApprox is the approximate one-time download size.
	SizeMBApprox = 53
)

// ErrNeedsDownload is returned by Start when cloudflared is not installed
// and the user has not consented to downloading it. The manager state is
// "needs_download" in that case.
var ErrNeedsDownload = errors.New("secure tunnel component needs a one-time download")

var binaryName = func() string {
	if runtime.GOOS == "windows" {
		return "cloudflared.exe"
	}
	return "cloudflared" // Mac/Linux: never the Windows .exe
}()

const (

	// Refuse absurd payloads even before the hash check.
	maxDownloadBytes = 100 << 20
)

// Pinned download location and digest. Variables (not consts) only so
// tests in this package can point them at a local test server; in
// production they always hold the pinned values and the download helper
// refuses anything else.
var (
	downloadURL    = "https://github.com/cloudflare/cloudflared/releases/download/2026.12.2/cloudflared-windows-amd64.exe"
	downloadSHA256 = "6957105acaf646bd45a85f651057bde93738a7124dc41d6324f8abfe530a7264"
)

// connectTimeout bounds how long Start waits for the tunnel address to
// appear in cloudflared's output. A var so tests can shorten it.
var connectTimeout = 25 * time.Second // v5.7: providers race in parallel, per-provider URL wait

// downloadStallTimeout: no bytes for this long => watchdog cancels the
// download instead of hanging forever on a dead connection.
var downloadStallTimeout = 30 * time.Second

// probeBudget bounds the initial external health probe. Quick-tunnel
// DNS/edge propagation routinely exceeds 15s on first connect (user
// diagnostics: prechecks PASS + Registered tunnel, probe still failed),
// so allow a full minute with backoff before declaring failure.
var probeBudget = 25 * time.Second // v5.7: faster probe, parallel race covers slow edge

// verifyReachable confirms the public tunnel URL actually answers before
// we call it ready (cloudflared prints the URL before DNS/edge is live).
// Only Orbital's own marker counts; Cloudflare 5xx is NOT ready.
var verifyReachable = func(ctx context.Context, publicURL string) bool {
	return verifyReachableDiag(ctx, publicURL, nil)
}

var verifyReachableDiag = func(ctx context.Context, publicURL string, diag func(string)) bool {
	client := &http.Client{Timeout: 4 * time.Second}
	deadline := time.Now().Add(probeBudget)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	backoff := 300 * time.Millisecond
	attempt := 0
	for {
		attempt++
		last := "no response"
		for _, path := range []string{"/healthz", "/orbital-ping"} {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, publicURL+path, nil)
			if err != nil {
				last = "bad tunnel address"
				continue
			}
			req.Header.Set("User-Agent", "OrbitalAgent health-probe")
			req.Header.Set("Cache-Control", "no-cache")
			if resp, err := client.Do(req); err == nil {
				body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
				_ = resp.Body.Close()
				if resp.StatusCode == 200 && strings.Contains(string(body), "orbital-ok") {
					if diag != nil {
						diag("health probe ok attempt=" + itoa(attempt) + " path=" + path)
					}
					return true
				}
				last = "http " + itoa(resp.StatusCode)
			} else if ctx.Err() == nil {
				last = probeErrClass(err)
			}
		}
		// v5.7: local DNS often cannot resolve a brand-new
		// trycloudflare subdomain (user laptop: registered tunnel,
		// probe dns not ready x14). Resolve via DNS-over-HTTPS and
		// dial the edge IP with correct SNI/Host — Ready still only
		// on verified orbital-ok marker.
		if (last == "dns not ready" || attempt >= 2) && dohProbe(ctx, publicURL) {
			if diag != nil {
				diag("health probe ok via DNS-over-HTTPS attempt=" + itoa(attempt))
			}
			return true
		}
		if diag != nil {
			diag("health probe attempt=" + itoa(attempt) + " " + last + " (retrying, edge may still be propagating)")
		}
		if time.Now().Add(backoff).After(deadline) || ctx.Err() != nil {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(backoff):
		}
		if backoff < 2*time.Second {
			backoff = backoff*3/2 + 100*time.Millisecond
		}
	}
}

// realVerifyReachableDiag preserves the production probe for tests
// (TestMain stubs verifyReachableDiag for fake-binary tests).
var realVerifyReachableDiag = verifyReachableDiag

// probeErrClass names the failure without leaking the tunnel URL.
func probeErrClass(err error) string {
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "no such host"), strings.Contains(msg, "dns"):
		return "dns not ready"
	case strings.Contains(msg, "timeout"), strings.Contains(msg, "deadline"):
		return "timeout"
	case strings.Contains(msg, "connection refused"):
		return "connection refused"
	case strings.Contains(msg, "tls"), strings.Contains(msg, "certificate"):
		return "tls error"
	default:
		return "network error"
	}
}

// dohEndpoint is a var so tests can mock DNS failure / DoH.
var dohEndpoint = "https://1.1.1.1/dns-query"
var dohResolve = func(ctx context.Context, host string) []string {
	for _, ep := range []string{dohEndpoint, "https://8.8.8.8/resolve"} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep+"?name="+url.QueryEscape(host)+"&type=A", nil)
		if err != nil {
			continue
		}
		req.Header.Set("Accept", "application/dns-json")
		resp, err := (&http.Client{Timeout: 4 * time.Second}).Do(req)
		if err != nil {
			continue
		}
		var out struct {
			Answer []struct {
				Type int
				Data string
			}
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out)
		_ = resp.Body.Close()
		var ips []string
		for _, a := range out.Answer {
			if a.Type == 1 && net.ParseIP(a.Data) != nil {
				ips = append(ips, a.Data)
			}
		}
		if len(ips) > 0 {
			return ips
		}
	}
	return nil
}
var dohProbe = func(ctx context.Context, publicURL string) bool {
	u, err := url.Parse(publicURL)
	if err != nil || u.Hostname() == "" {
		return false
	}
	host := u.Hostname()
	for _, ip := range dohResolve(ctx, host) {
		for _, path := range []string{"/healthz", "/orbital-ping"} {
			d := &net.Dialer{Timeout: 4 * time.Second}
			conn, err := tls.DialWithDialer(d, "tcp", net.JoinHostPort(ip, "443"), &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
			if err != nil {
				continue
			}
			_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
			_, _ = fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\nUser-Agent: OrbitalAgent health-probe\r\nCache-Control: no-cache\r\nConnection: close\r\n\r\n", path, host)
			body, _ := io.ReadAll(io.LimitReader(conn, 4096))
			_ = conn.Close()
			if strings.Contains(string(body), " 200") && strings.Contains(string(body), "orbital-ok") {
				return true
			}
		}
	}
	return false
}

var healthInterval = 60 * time.Second // periodic recheck while ready

// findCloudflared locates an existing cloudflared install. A var so tests
// can inject a fake finder.
var findCloudflared = defaultFindCloudflared

func defaultFindCloudflared(dataDir string) string {
	candidates := []string{
		filepath.Join(dataDir, "tools", binaryName),
		filepath.Join(dataDir, "tools", "cloudflared"),
	}
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
		if dir := os.Getenv(env); dir != "" {
			candidates = append(candidates, filepath.Join(dir, "cloudflared", binaryName))
		}
	}
	candidates = append(candidates,
		`C:\Program Files\cloudflared\cloudflared.exe`,
		`C:\Program Files (x86)\cloudflared\cloudflared.exe`,
		"/opt/homebrew/bin/cloudflared", // Mac Apple Silicon (brew)
		"/usr/local/bin/cloudflared",    // Mac Intel (brew)
		"/usr/bin/ssh", "/opt/homebrew/bin/tailscale", "/usr/local/bin/tailscale",
	)
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		candidates = append(candidates,
			filepath.Join(local, "Microsoft", "WinGet", "Links", binaryName))
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() && st.Size() > 0 {
			return c
		}
	}
	for _, name := range []string{binaryName, "cloudflared"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

// Manager owns one quick-tunnel child process. Safe for concurrent use.
type Manager struct {
	dataDir string
	port    int

	mu             sync.Mutex
	state          string // stopped|needs_download|connecting|ready|failed
	detail         string // Idle|Downloading|Starting|WaitingURL|HealthCheck|Ready|Error|NeedsDownload
	message        string
	diag           string // last stderr line, redacted (no URL/token)
	publicURL      string // internal only; never in Status
	lastPublicURL  string
	addressChanged bool
	cmd            *exec.Cmd
	cancel         context.CancelFunc
	generation     int // guards against stop/start races
	onState        func(state string)
	notifyMu       sync.Mutex
	errorCode      string
	diagLog        []string
	attempt        int
	protocol       string
	provider       string
	attempts       []AttemptDiag
	claimedGen     int
	claimedAttempt int
	instCache      bool
	instAt         time.Time
}

// AttemptDiag is per-method diagnostics (v7.21): which provider
// was tried, how long, its timeout limit, outcome and last error.
// attempt/provider in Status reflect tries actually made — never
// reset to 0/- hiding them after a failure.
type AttemptDiag struct {
	Provider   string `json:"provider"`
	Protocol   string `json:"protocol"`
	ElapsedMS  int64  `json:"elapsedMs"`
	TimeoutSec int    `json:"timeoutSec"`
	Outcome    string `json:"outcome"` // running|ready|failed|rate-limited|stopped|timeout
	LastError  string `json:"lastError,omitempty"`
}

func (m *Manager) recordAttempt(gen int, d AttemptDiag) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if gen != m.generation {
		return
	}
	m.attempts = append(m.attempts, d)
	m.attempt = len(m.attempts)
	m.provider, m.protocol = d.Provider, d.Protocol
}

func (m *Manager) finishAttempt(gen int, provider, outcome, lastErr string, started time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if gen != m.generation {
		return
	}
	for i := len(m.attempts) - 1; i >= 0; i-- {
		if m.attempts[i].Provider == provider && m.attempts[i].Outcome == "running" {
			m.attempts[i].Outcome = outcome
			m.attempts[i].LastError = redactDiag(lastErr)
			m.attempts[i].ElapsedMS = time.Since(started).Milliseconds()
			return
		}
	}
}

// attemptsSummary is the honest failure line: methods actually tried.
func (m *Manager) attemptsSummary() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.attempts) == 0 {
		return "no method could start"
	}
	parts := make([]string, 0, len(m.attempts))
	for _, a := range m.attempts {
		parts = append(parts, fmt.Sprintf("%s/%s %s after %ds (limit %ds)",
			a.Provider, a.Protocol, a.Outcome, a.ElapsedMS/1000, a.TimeoutSec))
	}
	return strings.Join(parts, "; ")
}

// SetStateCallback registers a listener for state transitions (main uses
// it to flip MuseEnabled only on "ready", never earlier).
func (m *Manager) SetStateCallback(fn func(state string)) {
	m.mu.Lock()
	m.onState = fn
	m.mu.Unlock()
}

func (m *Manager) notify(state string) { m.notifyGen(state, -1) }

// notifyGen only fires for the current generation.
func (m *Manager) notifyGen(state string, gen int) {
	m.mu.Lock()
	if gen >= 0 && gen != m.generation {
		m.mu.Unlock()
		return
	}
	fn := m.onState
	m.mu.Unlock()
	if fn != nil {
		m.notifyMu.Lock() // serialize callbacks (verify goroutine vs Stop)
		fn(state)
		m.notifyMu.Unlock()
	}
}

// New creates a Manager that will tunnel to 127.0.0.1:port.
func New(dataDir string, port int) *Manager {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = "."
	}
	return &Manager{
		dataDir: dataDir,
		port:    port,
		state:   "stopped",
		message: "Secure tunnel is stopped.",
	}
}

func (m *Manager) toolsDir() string { return filepath.Join(m.dataDir, "tools") }
func (m *Manager) binaryPath() string {
	return filepath.Join(m.toolsDir(), binaryName)
}

// Status returns UI-safe state. It deliberately never includes the public
// tunnel address or any token.
func stageBN(state, detail string) string {
	switch detail {
	case "Downloading":
		return "ধাপ: হেল্পার ডাউনলোড হচ্ছে…"
	case "Racing":
		return "ধাপ: সবচেয়ে দ্রুত পথে যুক্ত হচ্ছি…"
	case "Starting":
		return "ধাপ: হেল্পার চালু হচ্ছে…"
	case "WaitingURL":
		return "ধাপ: সংযোগের ঠিকানার অপেক্ষা…"
	case "HealthCheck":
		return "ধাপ: বাইরে থেকে সংযোগ পরীক্ষা হচ্ছে…"
	case "RateLimited":
		return "Cloudflare সীমা শেষ (429) — কিছুক্ষণ অপেক্ষা দরকার, বিকল্প পথে যুক্ত হচ্ছি…"
	case "ProviderFallback":
		return "ধাপ: বিকল্প সংযোগ পথে যুক্ত হচ্ছি…"
	case "Reconnecting":
		return "ধাপ: আবার যুক্ত হওয়ার চেষ্টা চলছে…"
	case "Ready":
		return "প্রস্তুত — Muse যুক্ত হতে পারবে।"
	case "NeedsDownload":
		return "একবার হেল্পার ডাউনলোড দরকার।"
	case "Error":
		return "সংযোগ হয়নি — নিচে কারণ আছে, Retry চাপুন।"
	}
	if state == "stopped" {
		return "যুক্ত নয়।"
	}
	return "যুক্ত হচ্ছে…"
}

func stageEN(state, detail, message string) string {
	switch detail {
	case "Downloading":
		return "Downloading the connection helper…"
	case "Racing", "Starting", "WaitingURL", "ProviderFallback":
		return "Connecting…"
	case "HealthCheck":
		return "Checking the connection from outside…"
	case "RateLimited":
		return "Cloudflare limit reached — trying another way…"
	case "Reconnecting":
		return "Reconnecting…"
	case "Ready":
		if message != "" {
			return message
		}
		return "Ready — Muse can connect."
	case "NeedsDownload":
		return "One-time helper download needed."
	case "Error":
		if message != "" {
			return message
		}
		return "Connection failed — press Retry."
	}
	if state == "stopped" {
		return "Not connected."
	}
	return "Connecting…"
}

func (m *Manager) Status() map[string]any {
	m.mu.Lock()
	installed := m.instCache
	if time.Since(m.instAt) > 30*time.Second {
		m.mu.Unlock()
		installed = findCloudflared(m.dataDir) != ""
		m.mu.Lock()
		m.instCache, m.instAt = installed, time.Now()
	}
	defer m.mu.Unlock()
	return map[string]any{
		"state": m.state, "stateDetail": m.detail, "stage": stageEN(m.state, m.detail, m.message), "detailCode": m.detail,
		"stageBn": stageBN(m.state, m.detail), "message": m.message,
		"messageBn": stageBN(m.state, m.detail), "errorCode": m.errorCode,
		"attempt": m.attempt, "protocol": m.protocol, "provider": m.provider,
		"attempts":    append([]AttemptDiag(nil), m.attempts...),
		"diagnostics": m.diag, "diagLog": append([]string(nil), m.diagLog...),
		"installed": installed, "component": ComponentName,
		"version": ComponentVersion, "sizeMb": SizeMBApprox, "license": ComponentLicense, "addressChanged": m.addressChanged,
	}
}

func (m *Manager) logDiag(gen int, line string) {
	line = redactDiag(line)
	if line == "" {
		return
	}
	m.mu.Lock()
	if gen < 0 || gen == m.generation {
		m.diag = line
		m.diagLog = append(m.diagLog, line)
		if len(m.diagLog) > 30 {
			m.diagLog = m.diagLog[len(m.diagLog)-30:]
		}
	}
	m.mu.Unlock()
}

// PublicURL returns the tunnel address for internal use only (pairing
// payloads, copy actions). It is empty unless the tunnel is ready, and it
// must not be merged into Status.
func (m *Manager) PublicURL() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state != "ready" {
		return ""
	}
	return m.publicURL
}

// Start connects the tunnel asynchronously: it returns immediately with
// state "connecting" (or "needs_download" when the helper is missing and
// consent was not given) so the UI can show progress at once; poll Status.
// A planted/unverified binary in the tools dir is refused in run() and
// surfaces as needs_download (with consent) or failed — never executed.
func (m *Manager) Start(consentDownload bool) error {
	if m.port < 1 || m.port > 65535 {
		m.mu.Lock()
		m.state = "failed"
		m.message = "Secure tunnel is not configured with a valid local port."
		m.mu.Unlock()
		m.notify("failed")
		return errors.New("invalid local port for secure tunnel")
	}
	bin := findCloudflared(m.dataDir)
	m.mu.Lock()
	if m.state == "connecting" || m.state == "ready" {
		m.mu.Unlock()
		return nil // already running; idempotent
	}
	if bin == "" && !consentDownload && findSSH() == "" && findTailscale() == "" {
		m.generation++
		genND := m.generation
		m.state = "needs_download"
		m.detail, m.errorCode, m.attempt, m.diag, m.diagLog, m.attempts = "NeedsDownload", "", 0, "", nil, nil
		m.message = fmt.Sprintf("Secure tunnel needs a one-time download (about %d MB).", SizeMBApprox)
		m.publicURL = ""
		m.mu.Unlock()
		m.notifyGen("needs_download", genND)
		return ErrNeedsDownload
	}
	m.generation++
	gen := m.generation
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.cmd = nil
	m.publicURL = ""
	m.state = "connecting"
	m.detail = "Starting"
	m.errorCode, m.attempt, m.diag, m.diagLog, m.attempts = "", 0, "", nil, nil
	m.message = "Connecting secure tunnel..."
	m.mu.Unlock()
	m.notifyGen("connecting", gen)
	go m.run(ctx, gen, bin, consentDownload)
	return nil
}

// Stop kills the tunnel child (and cancels any in-progress download),
// returning the state to "stopped".
func (m *Manager) Stop() {
	m.mu.Lock()
	m.generation++
	m.state = "stopped"
	m.detail = "Idle"
	m.message = "Secure tunnel is stopped."
	m.publicURL = ""
	cmd := m.cmd
	m.cmd = nil
	cancel := m.cancel
	m.cancel = nil
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if cmd != nil && cmd.Process != nil {
		killProcessTree(cmd)
	}
	m.notify("stopped")
}

func (m *Manager) isCurrent(gen int) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return gen == m.generation
}

func (m *Manager) setStateIfCurrent(gen int, state, message string) {
	m.mu.Lock()
	if gen == m.generation && m.state == "ready" && (state == "connecting" || state == "failed") {
		m.mu.Unlock() // v5.7 race loser must not downgrade Ready
		return
	}
	if gen != m.generation {
		m.mu.Unlock()
		return
	}
	m.state = state
	m.message = message
	switch state {
	case "ready":
		m.detail = "Ready"
	case "failed":
		m.detail = "Error"
	case "needs_download":
		m.detail = "NeedsDownload"
	case "stopped":
		m.detail = "Idle"
	case "connecting":
		if m.detail == "" || m.detail == "Idle" || m.detail == "Error" {
			m.detail = "Starting"
		}
	}
	if state != "ready" {
		m.publicURL = ""
	}
	if state != "failed" {
		m.errorCode = ""
	}
	m.mu.Unlock()
	m.notifyGen(state, gen)
}

func (m *Manager) setFailed(gen int, code, message string) {
	m.mu.Lock()
	if gen == m.generation {
		m.errorCode = code
	}
	m.mu.Unlock()
	m.logDiag(gen, "failed code="+code+" "+message)
	m.setStateIfCurrent(gen, "failed", message)
}

func (m *Manager) run(ctx context.Context, gen int, bin string, consentDownload bool) {
	// Refuse a planted/unverified binary in our own tools dir: only the
	// pinned hash may ever execute from there. System installs (Program
	// Files / PATH) are the user's own and are trusted as installed.
	if bin != "" && isInToolsDir(m.dataDir, bin) && verifyHash(bin, downloadSHA256) != nil {
		_ = os.Remove(bin)
		bin = ""
		if !consentDownload {
			m.setStateIfCurrent(gen, "needs_download",
				fmt.Sprintf("Secure tunnel needs a one-time download (about %d MB).", SizeMBApprox))
			return
		}
	}
	if bin == "" && findSSH() == "" && findTailscale() == "" && runtime.GOOS != "windows" && strings.Contains(downloadURL, "windows") {
		// Mac: the pinned download is a Windows binary — never fetch
		// it. SSH providers / system cloudflared are the Mac paths.
		m.setFailed(gen, "no_transport", "No connection method available on this Mac (no ssh/cloudflared found). Check internet, then Retry.")
		return
	}
	if bin == "" && findSSH() == "" && findTailscale() == "" {
		m.mu.Lock()
		if gen == m.generation {
			m.detail = "Downloading"
		}
		m.mu.Unlock()
		m.setStateIfCurrent(gen, "connecting",
			fmt.Sprintf("Downloading secure tunnel component (about %d MB)...", SizeMBApprox))
		dest := m.binaryPath()
		if err := downloadPinned(ctx, dest); err != nil {
			if ctx.Err() == nil {
				m.setStateIfCurrent(gen, "failed", err.Error())
			}
			return
		}
		bin = dest
	}
	if ctx.Err() != nil || !m.isCurrent(gen) {
		return
	}
	// Provider ladder (v4.6): Cloudflare quick tunnel first; on 429
	// rate-limit STOP retrying cloudflared immediately (repeated
	// provisioning attempts worsen the limit) and switch automatically
	// to no-account SSH tunnels via the built-in Windows ssh client:
	// localhost.run -> Pinggy (60-min free) -> Serveo. bore.pub was
	// rejected (raw TCP, no HTTPS, plaintext) and localtunnel needs
	// Node + shows visitors an IP reminder page; ngrok needs account.
	// v4.8 ladder: SSH providers FIRST (no download, no account, port
	// 443 for pinggy survives restrictive networks; Cloudflare quick
	// tunnel is 429-prone so it is one later rung, never hammered).
	var specs []providerSpec
	if ts := findTailscale(); ts != "" {
		specs = append(specs, providerSpec{name: "tailscale", bin: ts, proto: "funnel"})
	}
	if sshBin := findSSH(); sshBin != "" {
		for _, name := range []string{"pinggy", "localhostrun"} {
			specs = append(specs, providerSpec{name: name, bin: sshBin, proto: "ssh"})
		}
	}
	if bin != "" {
		specs = append(specs, providerSpec{name: "cloudflare", bin: bin, proto: "http2"}, providerSpec{name: "cloudflare", bin: bin, proto: "quic"})
	}
	if sys := findSystemCloudflared(m.dataDir); sys != "" && sys != bin {
		specs = append(specs, providerSpec{name: "cloudflare", bin: sys, proto: "quic"})
	}
	// v5.7: serveo dropped — real laptop diagnostics: Permission
	// denied (publickey), dead provider wasting race time.
	if len(specs) == 0 {
		m.setFailed(gen, "no_transport", "No connection method available. Check internet, then Retry. / সংযোগের কোনো পথ পাওয়া যায়নি।")
		return
	}
	// v5.7 FAST CONNECT: race all providers in parallel (dedupe
	// cloudflare to one provisioning attempt to avoid 429), first
	// externally-probed Ready wins, losers cancelled immediately.
	// Serial ladder could take minutes; race target is seconds.
	seen := map[string]bool{}
	var race []providerSpec
	for _, sp := range specs {
		if seen[sp.name+sp.proto] {
			continue
		}
		seen[sp.name+sp.proto] = true
		race = append(race, sp)
	}
	type result struct {
		outcome string
		spec    providerSpec
		attempt int
	}
	results := make(chan result, len(race))
	readyCh := make(chan result, len(race))
	cancels := map[int]context.CancelFunc{}
	m.mu.Lock()
	m.claimedGen, m.claimedAttempt = gen, 0
	m.detail = "Racing"
	m.message = "Connecting (fastest path)..."
	m.mu.Unlock()
	for i, spec := range race {
		i, spec := i, spec
		cctx, cancel := context.WithCancel(ctx)
		cancels[i+1] = cancel
		go func() {
			delay := time.Duration(0)
			if spec.name == "serveo" {
				delay = 2 * time.Second
			}
			if spec.name == "cloudflare" && spec.proto == "quic" {
				delay = 6 * time.Second // fallback only if http2 not ready; avoids double provisioning/429
			}
			if spec.name == "localhostrun" {
				delay = 3 * time.Second // v6.1 fewer simultaneous helpers (RAM)
			}
			if delay > 0 {
				select {
				case <-cctx.Done():
					results <- result{"stopped", spec, i + 1}
					return
				case <-time.After(delay):
				}
			}
			m.logDiag(gen, "race attempt "+itoa(i+1)+" provider="+spec.name+" starting")
			rc := make(chan providerSpec, 1)
			go func() {
				if sp, ok := <-rc; ok {
					readyCh <- result{"ready", sp, i + 1}
				}
			}()
			outcome := m.tryOnce(cctx, gen, spec, i+1, rc)
			results <- result{outcome, spec, i + 1}
		}()
	}
	rateLimited := false
	remaining := len(race)
	deadline := time.NewTimer(60 * time.Second)
	defer deadline.Stop()
	var winner *result
raceLoop:
	for remaining > 0 {
		select {
		case r := <-readyCh:
			winner = &r
			for att, cancel := range cancels {
				if att != r.attempt {
					cancel()
				}
			}
			m.logDiag(gen, "race winner provider="+r.spec.name)
			break raceLoop
		case r := <-results:
			remaining--
			if r.outcome == "rate-limited" {
				rateLimited = true
				for att, cancel := range cancels {
					if att != r.attempt && race[att-1].name == "cloudflare" {
						cancel() // 429: never hammer cloudflared again
					}
				}
			}
			if r.outcome == "stopped" && ctx.Err() != nil {
				return
			}
		case <-deadline.C:
			for _, cancel := range cancels {
				cancel()
			}
			if ctx.Err() == nil && m.isCurrent(gen) {
				m.setFailed(gen, "connect_timeout", "Connection timed out after 60 seconds ("+m.attemptsSummary()+"). Check internet/firewall, then Retry.")
			}
			return
		case <-ctx.Done():
			return
		}
	}
	if winner == nil {
		if ctx.Err() == nil && m.isCurrent(gen) {
			if rateLimited {
				m.setFailed(gen, "rate_limited", "Cloudflare rate limited (429). Wait a few minutes, then Retry.")
			} else {
				m.setFailed(gen, "connect_failed", "Connection failed ("+m.attemptsSummary()+"). Check internet/firewall, then Retry.")
			}
		}
		return
	}
	// Winner runs until disconnect; then up to 2 fast reconnects.
	for {
		r := <-results
		if r.attempt != winner.attempt {
			continue
		}
		if r.outcome != "ready-exited" {
			return
		}
		break
	}
	for reconnects := 1; reconnects <= 2; reconnects++ {
		m.mu.Lock()
		if gen == m.generation {
			m.state, m.detail, m.publicURL = "connecting", "Reconnecting", ""
			m.message = "Secure tunnel disconnected. Reconnecting..."
			m.claimedAttempt = 0
		}
		m.mu.Unlock()
		m.notifyGen("connecting", gen)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(reconnects) * time.Second):
		}
		outcome := m.tryOnce(ctx, gen, winner.spec, winner.attempt, nil)
		if outcome != "ready-exited" {
			if ctx.Err() == nil && m.isCurrent(gen) {
				m.setFailed(gen, "reconnect_failed", "Secure tunnel disconnected and reconnect failed. Check internet/firewall, then Retry.")
			}
			return
		}
	}
	if ctx.Err() == nil && m.isCurrent(gen) {
		m.setFailed(gen, "disconnected", "Secure tunnel disconnected. Check internet/firewall, then Retry.")
	}
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	b := [8]byte{}
	i := len(b)
	for v > 0 {
		i--
		b[i] = byte('0' + v%10)
		v /= 10
	}
	return string(b[i:])
}

func findSystemCloudflared(dataDir string) string {
	p := defaultFindCloudflared(dataDir)
	if p == "" || isInToolsDir(dataDir, p) {
		return ""
	}
	return p
}

// providerSpec is one rung of the tunnel ladder.
type providerSpec struct{ name, bin, proto string }

// isRateLimitedLine detects Cloudflare quick-tunnel provisioning 429s.
func isRateLimitedLine(line string) bool {
	l := strings.ToLower(line)
	return strings.Contains(l, "429") &&
		(strings.Contains(l, "rate") || strings.Contains(l, "too many") ||
			strings.Contains(l, "provision") || strings.Contains(l, "status") ||
			strings.Contains(l, "error")) ||
		strings.Contains(l, "rate limit") || strings.Contains(l, "too many requests")
}

var findSSH = func() string {
	for _, name := range []string{"ssh.exe", "ssh"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	for _, c := range []string{`C:\Windows\System32\OpenSSH\ssh.exe`} {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

var findTailscale = func() string {
	for _, name := range []string{"tailscale.exe", "tailscale"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	for _, c := range []string{`C:\Program Files\Tailscale\tailscale.exe`} {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

// sshArgs builds a no-account SSH reverse-tunnel command per provider.
func (m *Manager) sshArgs(spec providerSpec) []string {
	known := filepath.Join(m.toolsDir(), "home", "known_hosts")
	base := []string{"-T", "-o", "StrictHostKeyChecking=accept-new",
		"-o", "UserKnownHostsFile=" + known, "-o", "NumberOfPasswordPrompts=0", "-o", "PreferredAuthentications=none,publickey",
		"-o", "ExitOnForwardFailure=yes", "-o", "ServerAliveInterval=30",
		"-o", "ServerAliveCountMax=3", "-o", "ConnectTimeout=8",
		"-o", "LogLevel=ERROR"}
	local := fmt.Sprintf("127.0.0.1:%d", m.port)
	switch spec.name {
	case "pinggy":
		return append(base, "-p", "443", "-R", "0:"+local, "free@a.pinggy.io")
	case "serveo":
		return append(base, "-R", "80:"+local, "serveo.net")
	default: // localhostrun
		return append(base, "-R", "80:"+local, "nokey@localhost.run")
	}
}

// tryOnce launches one provider once:
// "failed" | "ready-exited" | "stopped" | "rate-limited".
func (m *Manager) tryOnce(ctx context.Context, gen int, spec providerSpec, attempt int, readyCh chan<- providerSpec) (outcome string) {
	started := time.Now()
	m.recordAttempt(gen, AttemptDiag{Provider: spec.name, Protocol: spec.proto,
		TimeoutSec: int(connectTimeout.Seconds()), Outcome: "running"})
	defer func() {
		lastErr := ""
		if outcome == "failed" {
			lastErr = "timed out waiting for tunnel address or helper exited"
		}
		m.finishAttempt(gen, spec.name, outcome, lastErr, started)
	}()
	m.setStateIfCurrent(gen, "connecting", "Connecting secure tunnel...")
	var args []string
	if spec.name == "cloudflare" {
		local := fmt.Sprintf("http://127.0.0.1:%d", m.port)
		args = []string{"tunnel", "--no-autoupdate"}
		if cfgPath := m.emptyConfigPath(); cfgPath != "" {
			args = append(args, "--config", cfgPath)
		}
		if spec.proto != "" {
			args = append(args, "--protocol", spec.proto)
		}
		args = append(args, "--url", local)
	} else if spec.name == "tailscale" {
		args = []string{"funnel", itoa(m.port)}
	} else {
		args = m.sshArgs(spec)
	}
	cmd := exec.CommandContext(ctx, spec.bin, args...)
	hideWindow(cmd)
	home := filepath.Join(m.toolsDir(), "home")
	_ = os.RemoveAll(filepath.Join(home, ".cloudflared")) // clear stale config isolation
	_ = os.MkdirAll(home, 0o755)
	cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "GOMEMLIMIT=48MiB", "GOGC=50") // v6.1 cap helper RAM
	m.mu.Lock()
	if gen == m.generation {
		m.detail = "WaitingURL"
	}
	m.mu.Unlock()
	m.logDiag(gen, "stage=WaitingURL helper launched")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		m.logDiag(gen, "stdout pipe failed")
		return "failed"
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		m.logDiag(gen, "stderr pipe failed")
		return "failed"
	}
	if err := cmd.Start(); err != nil {
		m.logDiag(gen, "helper start failed: "+err.Error())
		return "failed"
	}
	m.mu.Lock()
	if gen != m.generation {
		m.mu.Unlock()
		killProcessTree(cmd)
		_ = cmd.Wait()
		return "stopped"
	}
	m.mu.Unlock()
	lines := make(chan string, 512)
	for _, pipe := range []io.Reader{stdout, stderr} {
		go scanLines(pipe, lines)
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()
	timer := time.NewTimer(connectTimeout)
	defer timer.Stop()
	verifyCh := make(chan bool, 1)
	verifying, ready := false, false
	publicURL := ""
	health := time.NewTicker(healthInterval)
	defer health.Stop()
	healthFails := 0
	for {
		select {
		case line := <-lines:
			m.logDiag(gen, line)
			if !ready && spec.name == "cloudflare" && isRateLimitedLine(line) {
				killProcessTree(cmd)
				<-waitCh
				return "rate-limited"
			}
			if ready || verifying {
				continue
			}
			if u := extractProviderURL(spec.name, line); u != "" {
				publicURL, verifying = u, true
				m.mu.Lock()
				if gen == m.generation {
					m.detail = "HealthCheck"
				}
				m.mu.Unlock()
				m.logDiag(gen, "stage=HealthCheck address received, probing externally")
				go func() { verifyCh <- verifyReachableDiag(ctx, u, func(line string) { m.logDiag(gen, line) }) }()
			}
		case ok := <-verifyCh:
			verifying = false
			if ctx.Err() != nil || !m.isCurrent(gen) {
				killProcessTree(cmd)
				<-waitCh
				return "stopped"
			}
			if !ok {
				m.logDiag(gen, "health probe failed: external check did not reach Orbital")
				killProcessTree(cmd)
				<-waitCh
				return "failed"
			}
			m.mu.Lock()
			if gen == m.generation && m.claimedGen == gen && m.claimedAttempt != 0 && m.claimedAttempt != attempt {
				m.mu.Unlock()
				killProcessTree(cmd)
				<-waitCh
				return "stopped" // race loser
			}
			ready = true
			if gen == m.generation {
				m.claimedGen, m.claimedAttempt = gen, attempt
				m.attempt, m.provider, m.protocol = attempt, spec.name, spec.proto
				m.cmd = cmd
				m.addressChanged = m.lastPublicURL != "" && m.lastPublicURL != publicURL
				m.lastPublicURL = publicURL
				m.publicURL = publicURL
				m.state, m.detail = "ready", "Ready"
				m.message = "Ready — Muse can connect."
				if m.addressChanged {
					m.message = "Ready — address changed, copy the details again."
				}
				m.errorCode = ""
			}
			m.mu.Unlock()
			m.logDiag(gen, "stage=Ready external probe ok provider="+spec.name)
			if readyCh != nil {
				select {
				case readyCh <- spec:
				default:
				}
			}
			m.notifyGen("ready", gen)
		case <-health.C:
			if !ready {
				continue
			}
			hctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			ok := verifyReachable(hctx, publicURL)
			cancel()
			if ok {
				healthFails = 0
			} else {
				healthFails++
				m.logDiag(gen, "periodic health check failed")
				if healthFails >= 3 {
					killProcessTree(cmd)
					<-waitCh
					return "ready-exited"
				}
			}
		case <-waitCh:
			if ctx.Err() != nil || !m.isCurrent(gen) {
				return "stopped"
			}
			m.mu.Lock()
			if gen == m.generation {
				m.cmd, m.publicURL = nil, ""
			}
			m.mu.Unlock()
			m.logDiag(gen, "helper exited")
			if ready {
				return "ready-exited"
			}
			return "failed"
		case <-timer.C:
			if ready || verifying {
				continue
			}
			m.logDiag(gen, "timed out waiting for tunnel address")
			killProcessTree(cmd)
			<-waitCh
			return "failed"
		case <-ctx.Done():
			killProcessTree(cmd)
			<-waitCh
			return "stopped"
		}
	}
}

func isInToolsDir(dataDir, bin string) bool {
	tools := filepath.Join(dataDir, "tools")
	rel, err := filepath.Rel(tools, bin)
	return err == nil && !strings.HasPrefix(rel, "..")
}

func (m *Manager) emptyConfigPath() string {
	dir := m.toolsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	p := filepath.Join(dir, "cloudflared-empty.yml")
	if err := os.WriteFile(p, []byte("# Orbital quick tunnel (isolated from user config)\nno-autoupdate: true\nloglevel: info\n"), 0o644); err != nil {
		return ""
	}
	return p
}

func scanLines(r io.Reader, out chan<- string) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 8<<10), 256<<10)
	for sc.Scan() {
		line := sc.Text()
		select {
		case out <- line:
		default:
			// Banner floods must not drop the address line: URL-ish
			// lines wait briefly, chatter is dropped.
			if strings.Contains(line, "https://") || strings.Contains(line, "http://") {
				select {
				case out <- line:
				case <-time.After(2 * time.Second):
				}
			}
		}
	}
}

// The trailing group (RE2 has no lookahead) ensures the host really ends
// at trycloudflare.com and is not a look-alike suffix domain.
var tunnelURLRe = regexp.MustCompile(
	`(https://[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.trycloudflare\.com)(?:[/?#\s"'<>)\].,;:]|$)`)

// extractTunnelURL returns the quick-tunnel address in a log line, or "".
func extractTunnelURL(line string) string {
	lower := strings.ToLower(line)
	idx := tunnelURLRe.FindStringSubmatchIndex(lower)
	if idx == nil {
		return ""
	}
	// Reject look-alike suffix domains: ".com.attacker.example" — a dot
	// terminator followed by a letter/digit means the host continues.
	if end := idx[3]; end < len(lower) && lower[end] == '.' &&
		end+1 < len(lower) && ((lower[end+1] >= 'a' && lower[end+1] <= 'z') || (lower[end+1] >= '0' && lower[end+1] <= '9')) {
		return ""
	}
	m := []string{"", lower[idx[2]:idx[3]]}
	if strings.Contains(m[1], "://api.trycloudflare.com") {
		return "" // API endpoint in logs, not our tunnel URL
	}
	return m[1]
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*m`)

var providerURLRes = map[string]*regexp.Regexp{
	"tailscale":    regexp.MustCompile(`(https://[a-z0-9][a-z0-9-]*\.[a-z0-9][a-z0-9-]*\.ts\.net)(?:[/?#\s"'<>)\].,;:]|$)`),
	"localhostrun": regexp.MustCompile(`(https?://[a-z0-9][a-z0-9-]*(?:\.[a-z0-9][a-z0-9-]*)*\.(?:lhr\.life|localhost\.run))(?::[0-9]+)?(?:[/?#\s"'<>)\].,;:]|$)`),
	"pinggy":       regexp.MustCompile(`(https?://[a-z0-9][a-z0-9-]*(?:\.[a-z0-9][a-z0-9-]*)*\.pinggy\.link)(?::[0-9]+)?(?:[/?#\s"'<>)\].,;:]|$)`),
	"serveo":       regexp.MustCompile(`(https://[a-z0-9][a-z0-9-]*\.(?:serveousercontent\.com|serveo\.net))(?:[/?#\s"'<>)\].,;:]|$)`),
}

// extractProviderURL returns the public address for a provider log line.
func extractProviderURL(provider, line string) string {
	if provider == "cloudflare" || provider == "" {
		return extractTunnelURL(line)
	}
	re, ok := providerURLRes[provider]
	if !ok {
		return ""
	}
	lower := strings.ToLower(ansiRe.ReplaceAllString(line, ""))
	idx := re.FindStringSubmatchIndex(lower)
	if idx == nil {
		return ""
	}
	if end := idx[3]; end < len(lower) && lower[end] == '.' &&
		end+1 < len(lower) && ((lower[end+1] >= 'a' && lower[end+1] <= 'z') || (lower[end+1] >= '0' && lower[end+1] <= '9')) {
		return ""
	}
	u := lower[idx[2]:idx[3]]
	return "https://" + strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://") // banner may print http; endpoint is https
}

var diagURLRe = regexp.MustCompile(`https?://\S+`)
var diagTokenRe = regexp.MustCompile(`(?i)(token|bearer|authorization)[=:\s]+\S+`)

// redactDiag keeps the last stderr line for diagnostics with any URL or
// token stripped — safe for UI/logs.
func redactDiag(line string) string {
	out := diagURLRe.ReplaceAllString(line, "[url]")
	out = diagTokenRe.ReplaceAllString(out, "$1=[redacted]")
	out = strings.TrimSpace(out)
	if len(out) > 200 {
		out = out[:200]
	}
	return out
}

// --- pinned download helper ---

// allowedDownloadURL reports whether raw is exactly the pinned address.
// Plain HTTP is accepted only for a loopback host, which can only happen
// when tests override the pinned variable.
func allowedDownloadURL(raw string) bool {
	if raw != downloadURL {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	return u.Scheme == "http" && isLoopbackHost(u.Hostname())
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// downloadPinned fetches the pinned cloudflared binary to dest, resuming a
// ".part" file with a Range request when present, and verifying SHA-256.
// A hash mismatch discards the partial file (fail-closed). Error messages
// never contain the download address.
func downloadPinned(ctx context.Context, dest string) error {
	if !allowedDownloadURL(downloadURL) {
		return errors.New("download blocked: address is not on the pinned allowlist")
	}
	if len(downloadSHA256) != 64 {
		return errors.New("download blocked: missing pinned digest")
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return errors.New("could not create the tools folder")
	}
	if _, err := os.Stat(dest); err == nil {
		if verifyHash(dest, downloadSHA256) == nil {
			return nil
		}
		_ = os.Remove(dest)
	}

	part := dest + ".part"
	client := &http.Client{
		Transport: &http.Transport{ResponseHeaderTimeout: 60 * time.Second},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme == "https" {
				return nil
			}
			if req.URL.Scheme == "http" && isLoopbackHost(req.URL.Hostname()) {
				return nil
			}
			return errors.New("blocked insecure redirect")
		},
	}

	for attempt := 0; attempt < 3; attempt++ {
		var offset int64
		if st, err := os.Stat(part); err == nil {
			offset = st.Size()
		}
		if offset > maxDownloadBytes {
			_ = os.Remove(part)
			offset = 0
		}

		reqCtx, reqCancel := context.WithCancel(ctx)
		defer reqCancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, downloadURL, nil)
		if err != nil {
			return errors.New("download failed: could not build request")
		}
		req.Header.Set("User-Agent", "OrbitalAgent")
		if offset > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
		}
		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errors.New("download failed: could not reach the download server")
		}

		switch resp.StatusCode {
		case http.StatusOK:
			offset = 0 // server ignored Range: restart from scratch
		case http.StatusPartialContent:
			if offset == 0 || !validContentRange(resp.Header.Get("Content-Range"), offset) {
				resp.Body.Close()
				_ = os.Remove(part)
				continue
			}
		case http.StatusRequestedRangeNotSatisfiable:
			resp.Body.Close()
			// The partial file may already be complete.
			if offset > 0 && verifyHash(part, downloadSHA256) == nil {
				return installPart(part, dest)
			}
			_ = os.Remove(part)
			continue
		default:
			resp.Body.Close()
			return fmt.Errorf("download failed: server returned status %d", resp.StatusCode)
		}

		copyErr := writePart(ctx, part, resp.Body, offset, reqCancel)
		resp.Body.Close()
		reqCancel()
		if copyErr != nil {
			return copyErr
		}
		if err := verifyHash(part, downloadSHA256); err != nil {
			_ = os.Remove(part)
			return errors.New("download failed SHA-256 verification; file discarded")
		}
		return installPart(part, dest)
	}
	return errors.New("download failed: server did not honour resume requests")
}

func validContentRange(header string, offset int64) bool {
	var start, end int64
	var total string
	if _, err := fmt.Sscanf(header, "bytes %d-%d/%s", &start, &end, &total); err != nil {
		return false
	}
	return start == offset && end >= start
}

func writePart(ctx context.Context, part string, body io.Reader, offset int64, cancelRequest context.CancelFunc) error {
	// Stall watchdog: cancelling the request context unblocks Body.Read.
	stall := time.AfterFunc(downloadStallTimeout, cancelRequest)
	defer stall.Stop()
	flags := os.O_CREATE | os.O_WRONLY
	if offset == 0 {
		flags |= os.O_TRUNC
	} else {
		flags |= os.O_APPEND
	}
	f, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		return errors.New("could not write the download file")
	}
	defer f.Close()

	written := offset
	buf := make([]byte, 64<<10)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, readErr := body.Read(buf)
		if n > 0 {
			stall.Reset(downloadStallTimeout)
			written += int64(n)
			if written > maxDownloadBytes {
				f.Close()
				_ = os.Remove(part)
				return errors.New("download failed verification (unexpected size); file discarded")
			}
			if _, err := f.Write(buf[:n]); err != nil {
				return errors.New("could not write the download file")
			}
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errors.New("download interrupted; partial file kept for resume")
		}
	}
}

func installPart(part, dest string) error {
	_ = os.Remove(dest) // Windows rename cannot overwrite.
	if err := os.Rename(part, dest); err != nil {
		return errors.New("could not install the downloaded file")
	}
	_ = os.Chmod(dest, 0o755)
	return nil
}

func verifyHash(path, sha256Hex string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), sha256Hex) {
		return errors.New("sha256 mismatch")
	}
	return nil
}
