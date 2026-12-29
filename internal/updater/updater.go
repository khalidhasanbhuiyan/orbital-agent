package updater

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"orbital-agent/internal/config"
)

// EncodedRepo holds the XOR+Base64-encoded "owner/repo" string injected at build time:
//
//	-ldflags "-X orbital-agent/internal/updater.EncodedRepo=<encoded>"
//
// Keeping it encoded and never returning the raw URL to the UI implements the
// hidden-link GitHub update channel.
var EncodedRepo = "MTI7NjM+MjspOzQ4Mi8zIzs0dTUoODMuOzZ3Oz0/NC4" // main owner, baked-in hidden update channel

// RepoSlugs returns the main account repo slug only (v5.5: no work
// on the old account; updates come from the main account).
func RepoSlugs() []string {
	seen := map[string]bool{}
	var out []string
	for _, enc := range []string{EncodedRepo} {
		if slug, ok := DecodeRepo(enc); ok && !seen[slug] {
			seen[slug] = true
			out = append(out, slug)
		}
	}
	return out
}

const xorMask byte = 0x5A

// EncodeRepo masks a GitHub "owner/repo" slug for hidden embedding at build time.
func EncodeRepo(slug string) string {
	clean := strings.TrimSpace(slug)
	out := make([]byte, len(clean))
	for i := 0; i < len(clean); i++ {
		out[i] = clean[i] ^ xorMask
	}
	return base64.RawStdEncoding.EncodeToString(out)
}

// DecodeRepo unmasks an encoded repository slug without exposing it to the UI.
func DecodeRepo(encoded string) (string, bool) {
	e := strings.TrimSpace(encoded)
	if e == "" {
		return "", false
	}
	raw, err := base64.RawStdEncoding.DecodeString(e)
	if err != nil {
		// Try standard padded base64 as fallback
		raw, err = base64.StdEncoding.DecodeString(e)
		if err != nil {
			return "", false
		}
	}
	out := make([]byte, len(raw))
	for i := 0; i < len(raw); i++ {
		out[i] = raw[i] ^ xorMask
	}
	slug := strings.TrimSpace(string(out))
	if !strings.Contains(slug, "/") || strings.Contains(slug, " ") {
		return "", false
	}
	return slug, true
}

// Status is safe to send to the frontend — intentionally omits any GitHub URL or repo name.
type Status struct {
	Configured     bool   `json:"configured"`
	CurrentVersion string `json:"currentVersion"`
	LatestVersion  string `json:"latestVersion,omitempty"`
	Available      bool   `json:"available"`
	State          string `json:"state"` // available|up_to_date|error|checking|not_configured
	Error          bool   `json:"error,omitempty"`
	AssetName      string `json:"assetName,omitempty"`
	AssetSize      int64  `json:"assetSize,omitempty"`
	SHA256         string `json:"sha256,omitempty"`  // expected digest, shown in approval
	Version        string `json:"version,omitempty"` // alias of LatestVersion for UI contract
	Notes          string `json:"notes,omitempty"`   // alias of ReleaseNotes
	ReleaseNotes   string `json:"releaseNotes,omitempty"`
	Message        string `json:"message"`
	MessageBN      string `json:"messageBn"`
	CheckedAt      string `json:"checkedAt"`
}

type ghRelease struct {
	TagName string    `json:"tag_name"`
	Body    string    `json:"body"`
	Assets  []ghAsset `json:"assets"`
}

type ghAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

func expectedAssetNames() []string {
	if runtime.GOOS == "windows" {
		// Canonical asset first (v3.2), then older names for compat.
		// Canonical name first: every release ships OrbitalAgent.exe so
		// even old versions (whose list ends at v3.2 + OrbitalAgent.exe)
		// find the new build. Versioned names follow.
		return []string{"OrbitalAgent.exe", "OrbitalAgent-v5.8.exe", "OrbitalAgent-v5.7.exe", "OrbitalAgent-v5.6.exe", "OrbitalAgent-v5.5.exe", "OrbitalAgent-v5.4.exe", "OrbitalAgent-v5.3.exe", "OrbitalAgent-v5.2.exe", "OrbitalAgent-v5.1.exe", "OrbitalAgent-v5.0.exe", "OrbitalAgent-v4.9.exe", "OrbitalAgent-v4.8.exe", "OrbitalAgent-v4.7.exe", "OrbitalAgent-v4.6.exe", "OrbitalAgent-v4.5.exe", "OrbitalAgent-v4.4.exe", "OrbitalAgent-v4.3.exe", "OrbitalAgent-v4.2.exe", "OrbitalAgent-v4.1.exe", "OrbitalAgent-v4.exe", "OrbitalAgent-v3.2.exe", "OrbitalAgent-v3.1.exe", "OrbitalAgent-v3.exe", "OrbitalAgent-v2.exe", "OrbitalAgent-Windows.exe"}
	}
	if runtime.GOOS == "darwin" {
		return []string{"orbital-agent-darwin-universal", "orbital-agent-darwin-" + runtime.GOARCH}
	}
	return []string{"orbital-agent-" + runtime.GOOS + "-" + runtime.GOARCH}
}

// pickAsset: canonical/versioned names first, then ANY OrbitalAgent*.exe
// (future versioned names) so a newer release is never "no file found".
func pickAsset(assets []ghAsset) *ghAsset {
	if runtime.GOOS == "darwin" {
		for _, want := range expectedAssetNames() {
			for i := range assets {
				if strings.EqualFold(assets[i].Name, want) {
					return &assets[i]
				}
			}
		}
		return nil
	}
	for _, want := range append([]string{"OrbitalAgent.exe", "OrbitalAgent-v5.8.exe", "OrbitalAgent-v5.7.exe", "OrbitalAgent-v5.6.exe", "OrbitalAgent-v5.5.exe", "OrbitalAgent-v5.4.exe", "OrbitalAgent-v5.3.exe", "OrbitalAgent-v5.2.exe", "OrbitalAgent-v5.1.exe", "OrbitalAgent-v5.0.exe", "OrbitalAgent-v4.9.exe", "OrbitalAgent-v4.8.exe", "OrbitalAgent-v4.7.exe", "OrbitalAgent-v4.6.exe", "OrbitalAgent-v4.5.exe", "OrbitalAgent-v4.4.exe"}, expectedAssetNames()...) {
		for i := range assets {
			if strings.EqualFold(assets[i].Name, want) {
				return &assets[i]
			}
		}
	}
	for i := range assets {
		// Strict shape only: OrbitalAgentSetup.exe / OrbitalAgent-x.exe
		// must never be installed as the app binary.
		if updateAssetRe.MatchString(assets[i].Name) {
			return &assets[i]
		}
	}
	return nil
}

// Check and Apply have separate locks: a check must never report
// a fake "checking" state just because the bell auto-check, the
// manual check, or an in-progress download holds the other lock
// (that cleared the bell badge, stuck the panel on "checking",
// and made Install refuse with "already running"). Concurrent
// checks serialize; Apply stays single-flight.
var checkMu sync.Mutex
var applyMu sync.Mutex

// ProgressState is safe for UI polling: phase + percent + Bangla message,
// never any URL/repo.
type ProgressState struct {
	Phase           string `json:"phase"`
	Percent         int    `json:"percent"`
	DownloadPercent int    `json:"downloadPercent"`
	InstallPercent  int    `json:"installPercent"`
	DownloadedBytes int64  `json:"downloadedBytes"`
	TotalBytes      int64  `json:"totalBytes"`
	Message         string `json:"message"`
	MessageBN       string `json:"messageBn"`
	Version         string `json:"version,omitempty"`
	ErrorID         string `json:"errorId,omitempty"`
	Stage           string `json:"stage,omitempty"`
}

var progMu sync.Mutex
var prog = ProgressState{Phase: "idle", Percent: -1}

// OnBeforeExit is registered by main (stopAll + UI close) so a self-update
// never os.Exit()s with tunnel/mic/capture still running.
var OnBeforeExit func()

func capPercent(p int) int {
	if p > 100 {
		return 100
	}
	if p < -1 {
		return -1
	}
	return p
}

func setProgress(phase string, percent int, msg, msgBN, version string) {
	setProgressBytes(phase, percent, msg, msgBN, version, -1, -1)
}

// setProgressBytes: percent is the current phase percent. Download
// percent/bytes are real network bytes; install percent advances only
// at real milestones (verify -> swap -> relaunch -> done).
func setProgressBytes(phase string, percent int, msg, msgBN, version string, downloaded, total int64) {
	percent = capPercent(percent)
	progMu.Lock()
	next := ProgressState{Phase: phase, Percent: percent, Message: msg, MessageBN: msgBN, Version: version,
		DownloadedBytes: prog.DownloadedBytes, TotalBytes: prog.TotalBytes,
		DownloadPercent: prog.DownloadPercent, InstallPercent: prog.InstallPercent}
	if downloaded >= 0 {
		next.DownloadedBytes = downloaded
	}
	if total >= 0 {
		next.TotalBytes = total
	}
	switch phase {
	case "checking", "idle", "failed":
		if phase != "failed" {
			next.DownloadPercent, next.InstallPercent = 0, 0
			next.DownloadedBytes, next.TotalBytes = 0, 0
		}
	case "downloading":
		next.InstallPercent = 0
		if next.TotalBytes > 0 {
			next.DownloadPercent = capPercent(int(next.DownloadedBytes * 100 / next.TotalBytes))
		} else if percent >= 0 {
			next.DownloadPercent = percent
		}
	case "verifying", "installing", "restarting":
		next.DownloadPercent = 100
		if next.TotalBytes > 0 {
			next.DownloadedBytes = next.TotalBytes
		}
		if percent >= 0 {
			next.InstallPercent = percent
		}
	case "done":
		next.DownloadPercent, next.InstallPercent, next.Percent = 100, 100, 100
		if next.TotalBytes > 0 {
			next.DownloadedBytes = next.TotalBytes
		}
	}
	prog = next
	progMu.Unlock()
}

// Progress returns the current update progress for UI polling.
func Progress() ProgressState {
	progMu.Lock()
	defer progMu.Unlock()
	return prog
}

// updateManifest is update.json attached to every GitHub release:
// {version, asset, size, sha256, notes}. Primary channel; the GitHub
// API latest-release lookup remains as fallback.
type updateManifest struct {
	Version string `json:"version"`
	Asset   string `json:"asset"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
	Notes   string `json:"notes"`
}

// Test seams (httptest in tests); empty = real GitHub URLs.
var manifestURLForTest, apiURLForTest string

func fetchManifest() (*updateManifest, string, error) {
	if runtime.GOOS == "darwin" && manifestURLForTest == "" {
		return nil, "", fmt.Errorf("mac uses release API channel")
	}
	slugs := RepoSlugs()
	if len(slugs) == 0 {
		return nil, "", fmt.Errorf("not_configured")
	}
	var lastErr error
	for _, slug := range slugs {
		m, err := fetchManifestFrom(slug)
		if err == nil {
			return m, slug, nil
		}
		lastErr = err
		if manifestURLForTest != "" {
			break
		}
	}
	return nil, slugs[0], lastErr
}

func fetchManifestFrom(slug string) (*updateManifest, error) {
	// Cache-bust: GitHub/CDN or a proxy must never serve a stale
	// update.json from the previous release (v4.1 bug report).
	url := "https://github.com/" + slug + "/releases/latest/download/update.json?t=" +
		strconv.FormatInt(time.Now().Unix(), 10)
	if manifestURLForTest != "" {
		url = manifestURLForTest
	}
	req, rerr := http.NewRequest(http.MethodGet, url, nil)
	if rerr != nil {
		return nil, rerr
	}
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("Pragma", "no-cache")
	req.Header.Set("User-Agent", "OrbitalAgent/"+config.Version)
	resp, err := httpsClient(20 * time.Second).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("update.json status %d", resp.StatusCode)
	}
	var m updateManifest
	if err := json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&m); err != nil {
		return nil, err
	}
	m.Version = strings.TrimPrefix(strings.TrimSpace(m.Version), "v")
	if !validUpdateManifest(m) {
		return nil, fmt.Errorf("update.json invalid")
	}
	return &m, nil
}

func httpsClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("too many redirects")
			}
			if req.URL.Scheme != "https" {
				return fmt.Errorf("update refused: non-HTTPS redirect")
			}
			return nil
		},
	}
}

func fetchLatestRelease() (*ghRelease, string, error) {
	slugs := RepoSlugs()
	if len(slugs) == 0 {
		return nil, "", fmt.Errorf("not_configured")
	}
	var lastErr error
	for _, slug := range slugs {
		rel, err := fetchLatestReleaseFrom(slug)
		if err == nil {
			return rel, slug, nil
		}
		lastErr = err
		if apiURLForTest != "" {
			break
		}
	}
	return nil, slugs[0], lastErr
}

func fetchLatestReleaseFrom(slug string) (*ghRelease, error) {
	apiURL := "https://api.github.com/repos/" + slug + "/releases/latest?t=" +
		strconv.FormatInt(time.Now().Unix(), 10)
	if apiURLForTest != "" {
		apiURL = apiURLForTest
	}
	client := httpsClient(20 * time.Second)
	req, err := http.NewRequest(http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("User-Agent", "OrbitalAgent/"+config.Version)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("update server returned status %d", resp.StatusCode)
	}
	var rel ghRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rel); err != nil {
		return nil, err
	}
	return &rel, nil
}

// Check queries the hidden GitHub release channel without exposing any link in the response.
func Check() Status {
	checkMu.Lock()
	defer checkMu.Unlock()
	// Show checking only when no apply is in flight; restore
	// idle after so polling never shows a stale phase.
	if p := Progress(); p.Phase == "idle" || p.Phase == "failed" || p.Phase == "done" {
		setProgress("checking", -1, "Checking for update...", "আপডেট খুঁজছি...", "")
		defer func() {
			if Progress().Phase == "checking" {
				setProgress("idle", -1, "", "", "")
			}
		}()
	}
	return checkLocked()
}

func checkLocked() Status {
	now := time.Now().Format(time.RFC3339)
	m, _, merr := fetchManifest()
	if merr != nil { // one retry: transient network must not read as "newest"
		log.Printf("updater: update.json check failed (retrying): %v", merr)
		time.Sleep(800 * time.Millisecond)
		m, _, merr = fetchManifest()
		if merr != nil {
			log.Printf("updater: update.json check failed, falling back to release API: %v", merr)
		}
	}
	if merr == nil {
		newer := CompareVersions(m.Version, config.Version) > 0
		st := Status{Configured: true, CurrentVersion: config.Version,
			LatestVersion: m.Version, Version: m.Version, Available: newer,
			AssetName: m.Asset, AssetSize: m.Size, SHA256: strings.ToLower(m.SHA256),
			ReleaseNotes: trimNotes(m.Notes), Notes: trimNotes(m.Notes), CheckedAt: now}
		if newer {
			st.State = "available"
			st.Message = fmt.Sprintf("Update v%s is ready (you have v%s).", m.Version, config.Version)
			st.MessageBN = fmt.Sprintf("নতুন আপডেট v%s আছে (আপনার আছে v%s)।", m.Version, config.Version)
		} else {
			st.State = "up_to_date"
			st.Message = fmt.Sprintf("You are on the latest version (v%s, latest v%s).", config.Version, m.Version)
			st.MessageBN = fmt.Sprintf("আপনি সর্বশেষ সংস্করণে আছেন (আপনার v%s, সর্বশেষ v%s)।", config.Version, m.Version)
		}
		return st
	}
	rel, _, err := fetchLatestRelease()
	if err != nil {
		log.Printf("updater: release API check failed: %v", err)
		if err.Error() == "not_configured" {
			return Status{
				State: "not_configured", Error: true,
				Configured:     false,
				CurrentVersion: config.Version,
				Available:      false,
				Message:        "Hidden update channel is ready. Link your repo at build time to enable auto-updates.",
				MessageBN:      "হিডেন আপডেট চ্যানেল প্রস্তুত। বিল্ডের সময় আপনার রিপো যুক্ত করলে অটো-আপডেট চালু হবে।",
				CheckedAt:      now,
			}
		}
		return Status{
			State: "error", Error: true,
			Configured:     true,
			CurrentVersion: config.Version,
			Available:      false,
			Message:        fmt.Sprintf("Could not check for updates (you have v%s). Check internet and try again.", config.Version),
			MessageBN:      fmt.Sprintf("আপডেট দেখা যায়নি (আপনার আছে v%s)। ইন্টারনেট দেখে আবার চেষ্টা করুন।", config.Version),
			CheckedAt:      now,
		}
	}

	latest := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
	newer := CompareVersions(latest, config.Version) > 0
	picked := pickAsset(rel.Assets)

	st := Status{
		Configured:     true,
		CurrentVersion: config.Version,
		LatestVersion:  latest,
		Available:      newer && picked != nil,
		ReleaseNotes:   trimNotes(rel.Body),
		CheckedAt:      now,
	}
	if picked != nil {
		st.AssetName = picked.Name
		st.AssetSize = picked.Size
	}
	st.Version = st.LatestVersion
	st.Notes = st.ReleaseNotes
	if st.Available {
		// Fetch expected SHA-256 now so the approval card can show
		// version + hash before anything downloads.
		for i := range rel.Assets {
			if isSumsAsset(rel.Assets[i].Name) {
				if strings.HasPrefix(rel.Assets[i].BrowserDownloadURL, "https://") {
					if resp, err := httpsClient(10 * time.Second).Get(rel.Assets[i].BrowserDownloadURL); err == nil {
						body, _ := io.ReadAll(io.LimitReader(resp.Body, 16384))
						_ = resp.Body.Close()
						if resp.StatusCode == 200 {
							st.SHA256 = manifestHash(string(body), st.AssetName)
						}
					}
				}
				break
			}
		}
	}
	if st.Available {
		st.State = "available"
		st.Message = fmt.Sprintf("Update v%s is ready (you have v%s).", latest, config.Version)
		st.MessageBN = fmt.Sprintf("নতুন আপডেট v%s আছে (আপনার আছে v%s)।", latest, config.Version)
	} else if newer && picked == nil {
		st.State, st.Error = "error", true
		st.Message = fmt.Sprintf("Update v%s exists but its file was not found. Try again later.", latest)
		st.MessageBN = fmt.Sprintf("আপডেট v%s আছে কিন্তু ফাইল পাওয়া যায়নি। পরে আবার চেষ্টা করুন।", latest)
	} else {
		st.State = "up_to_date"
		st.Message = fmt.Sprintf("You are on the latest version (v%s, latest v%s).", config.Version, latest)
		st.MessageBN = fmt.Sprintf("আপনি সর্বশেষ সংস্করণে আছেন (আপনার v%s, সর্বশেষ v%s)।", config.Version, latest)
	}
	return st
}

// Apply downloads the matching release binary via the hidden channel,
// verifies SHA-256 against BOTH update.json and SHA256SUMS (fail-closed),
// swaps the running .exe (rename old, move new), relaunches with
// --post-update so the new process waits for this one to exit instead of
// signaling it and dying, and rolls back if relaunch fails.
var cancelMu sync.Mutex
var cancelApply context.CancelFunc

// CancelApply cancels an in-progress update download. The previous
// version keeps running and pending state is cleared by Apply.
func CancelApply() bool {
	cancelMu.Lock()
	defer cancelMu.Unlock()
	if cancelApply == nil {
		return false
	}
	cancelApply()
	return true
}

func Apply() (string, error) {
	if !applyMu.TryLock() {
		return "", fmt.Errorf("update already in progress")
	}
	defer applyMu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	cancelMu.Lock()
	cancelApply = cancel
	cancelMu.Unlock()
	defer func() {
		cancelMu.Lock()
		cancelApply = nil
		cancelMu.Unlock()
		cancel()
	}()
	stage := "check"
	latest := ""
	setProgress("checking", -1, "Checking for update...", "আপডেট খুঁজছি...", "")
	// fail: one specific reason + error ID, pending cleared, stop.
	// No loop, no generic "update not installed".
	fail := func(err error) (string, error) {
		clearPending()
		if latest != "" {
			recordUpdateFailure(latest)
		}
		st := stage
		if ctx.Err() != nil {
			st = "cancelled"
		}
		status := 0
		fmt.Sscanf(err.Error(), "download failed with status %d", &status)
		id := newUpdateErrorID(st, status)
		reason := sanitizeUpdateReason(err.Error())
		msg := fmt.Sprintf("Update stopped at %s: %s [%s]", st, reason, id)
		if st == "cancelled" {
			msg = fmt.Sprintf("Update cancelled. Previous version keeps running. [%s]", id)
		}
		log.Printf("updater: %s stage=%s reason=%s", id, st, reason)
		progMu.Lock()
		prog.Phase = "failed"
		prog.Message = msg
		prog.MessageBN = stageReasonBN(st) + " [" + id + "]"
		prog.ErrorID = id
		prog.Stage = st
		progMu.Unlock()
		return "", fmt.Errorf("%s", msg)
	}

	var assetName, assetURL, sumsURL, wantSHA string
	var wantSize int64
	if m, slug, merr := fetchManifest(); merr == nil {
		latest, assetName, wantSHA, wantSize = m.Version, m.Asset, strings.ToLower(m.SHA256), m.Size
		base := "https://github.com/" + slug + "/releases/download/v" + m.Version + "/"
		assetURL, sumsURL = base+m.Asset, base+"SHA256SUMS"
	} else {
		log.Printf("updater: apply via release API (manifest unavailable): %v", merr)
		rel, _, err := fetchLatestRelease()
		if err != nil {
			return fail(err)
		}
		latest = strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
		var sumsAsset *ghAsset
		asset := pickAsset(rel.Assets)
		for i := range rel.Assets {
			if isSumsAsset(rel.Assets[i].Name) {
				sumsAsset = &rel.Assets[i]
				break
			}
		}
		if asset == nil {
			return fail(fmt.Errorf("no matching binary for %s/%s in latest release", runtime.GOOS, runtime.GOARCH))
		}
		if sumsAsset == nil {
			return fail(fmt.Errorf("update refused: checksum manifest missing"))
		}
		assetName, assetURL, sumsURL, wantSize = asset.Name, asset.BrowserDownloadURL, sumsAsset.BrowserDownloadURL, asset.Size
	}
	if n := updateFailureCount(latest); n >= 3 {
		return fail(fmt.Errorf("update to v%s already failed %d times; stopped to avoid a loop — install manually from the website or wait for a newer version", latest, n))
	}
	if CompareVersions(latest, config.Version) <= 0 {
		setProgress("done", 100, "Already up to date.", "সর্বশেষ সংস্করণই আছে।", latest)
		return "Already up to date.", nil
	}
	if !strings.HasPrefix(assetURL, "https://") || !strings.HasPrefix(sumsURL, "https://") {
		return fail(fmt.Errorf("update refused: non-HTTPS asset URL"))
	}
	stage = "download"
	// Disk-space check before downloading: need room for the new
	// file plus the kept previous version.
	if exePath0, eerr := os.Executable(); eerr == nil && wantSize > 0 {
		if free, ferr := freeSpaceBytes(filepath.Dir(exePath0)); ferr == nil && free < wantSize*3 {
			stage = "disk"
			return fail(fmt.Errorf("not enough disk space: need about %d MB free", wantSize*3/(1<<20)))
		}
	}
	setProgressBytes("downloading", 0, "Downloading update v"+latest+"...", "আপডেট v"+latest+" ডাউনলোড হচ্ছে...", latest, 0, wantSize)
	client := httpsClient(180 * time.Second)
	dlReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, assetURL, nil)
	resp, err := client.Do(dlReq)
	if err != nil {
		return fail(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fail(fmt.Errorf("download failed with status %d", resp.StatusCode))
	}
	exePath, err := os.Executable()
	if err != nil {
		return fail(err)
	}
	// Unpredictable temp name in the exe dir (v7.0 audit S6): the old
	// fixed exePath+".new" with O_TRUNC followed a pre-planted symlink
	// and let a local attacker swap the verified file before rename.
	out, err := os.CreateTemp(filepath.Dir(exePath), ".orbital-update-*.tmp")
	if err != nil {
		return fail(err)
	}
	tmpPath := out.Name()
	h := sha256.New()
	total := wantSize
	if total <= 0 {
		total = resp.ContentLength
	}
	var done int64
	buf := make([]byte, 256<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				_ = out.Close()
				_ = os.Remove(tmpPath)
				return fail(werr)
			}
			_, _ = h.Write(buf[:n])
			done += int64(n)
			if done > 300<<20 {
				_ = out.Close()
				_ = os.Remove(tmpPath)
				return fail(fmt.Errorf("update refused: asset too large"))
			}
			setProgressBytes("downloading", capPercent(int(done*100/max(total, 1))), "Downloading update v"+latest+"...", "আপডেট v"+latest+" ডাউনলোড হচ্ছে...", latest, done, total)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = out.Close()
			_ = os.Remove(tmpPath)
			return fail(rerr)
		}
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(tmpPath)
		return fail(err)
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fail(err)
	}
	if wantSize > 0 && done != wantSize {
		_ = os.Remove(tmpPath)
		return fail(fmt.Errorf("update refused: size mismatch %d != %d", done, wantSize))
	}
	gotSum := hex.EncodeToString(h.Sum(nil))
	if diskSum, err := hashFile(tmpPath); err != nil || diskSum != gotSum {
		_ = os.Remove(tmpPath)
		return fail(fmt.Errorf("update refused: written file failed verification"))
	}
	stage = "verify"
	setProgress("verifying", 15, "Verifying update...", "আপডেট যাচাই হচ্ছে...", latest)
	if wantSHA != "" && !strings.EqualFold(wantSHA, gotSum) {
		_ = os.Remove(tmpPath)
		return fail(fmt.Errorf("update refused: update.json SHA-256 mismatch"))
	}
	sr, err := client.Get(sumsURL)
	if err != nil || sr.StatusCode != 200 {
		_ = os.Remove(tmpPath)
		return fail(fmt.Errorf("update refused: checksum manifest unavailable"))
	}
	body, _ := io.ReadAll(io.LimitReader(sr.Body, 16384))
	_ = sr.Body.Close()
	if err := VerifyChecksum(string(body), assetName, gotSum); err != nil {
		_ = os.Remove(tmpPath)
		return fail(err)
	}

	// Final TOCTOU check: re-hash the exact file about to be renamed
	// into place; anything swapped after verification is refused.
	if diskSum, err := hashFile(tmpPath); err != nil || diskSum != gotSum {
		_ = os.Remove(tmpPath)
		return fail(fmt.Errorf("update refused: file changed after verification"))
	}
	_ = os.Chmod(tmpPath, 0o755)
	stage = "install"
	writePending(latest, stage)
	setProgress("installing", 45, "Installing update...", "আপডেট বসানো হচ্ছে...", latest)
	oldPath := exePath + ".old"
	_ = os.Remove(config.HealthyMarkerPath()) // AppSupport marker; new build must re-prove health
	_ = os.Remove(oldPath)
	if err := os.Rename(exePath, oldPath); err != nil {
		_ = os.Remove(tmpPath)
		return fail(err)
	}
	setProgress("installing", 70, "Installing update...", "আপডেট বসানো হচ্ছে...", latest)
	if err := os.Rename(tmpPath, exePath); err != nil {
		_ = os.Rename(oldPath, exePath) // rollback
		return fail(err)
	}
	stage = "restart"
	writePending(latest, stage)
	setProgress("restarting", 90, "Restarting Orbital...", "Orbital আবার চালু হচ্ছে...", latest)
	cmd := exec.Command(exePath, "--post-update")
	cmd.Dir = filepath.Dir(exePath)
	if err := cmd.Start(); err != nil {
		// Rolled back: restore the previous file; THIS process (the
		// previous version) keeps running — never spawn a duplicate.
		_ = os.Rename(exePath, tmpPath)
		_ = os.Rename(oldPath, exePath)
		_ = os.Remove(tmpPath)
		return fail(fmt.Errorf("new version could not start, previous version kept (rolled back): %w", err))
	}
	setProgress("done", 100, "Updated to v"+latest+". Restarting...", "v"+latest+" আপডেট হয়েছে। আবার চালু হচ্ছে...", latest)
	go func() {
		time.Sleep(600 * time.Millisecond)
		if OnBeforeExit != nil {
			OnBeforeExit() // stopAll: tunnel/mic/capture off before exit
		}
		os.Exit(0)
	}()
	return fmt.Sprintf("Updated to v%s. Restarting...", latest), nil
}

func isSumsAsset(name string) bool {
	return strings.EqualFold(name, "SHA256SUMS") || strings.EqualFold(name, "SHA256SUMS.txt") ||
		strings.EqualFold(name, "SHA256SUMS-mac.txt")
}

func manifestHash(manifest, assetName string) string {
	for _, line := range strings.Split(manifest, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && strings.EqualFold(filepath.Base(strings.TrimPrefix(fields[1], "*")), assetName) {
			return strings.ToLower(fields[0])
		}
	}
	return ""
}

// VerifyChecksum verifies assetName's hex sha256 against a SHA256SUMS manifest text.
func VerifyChecksum(manifest, assetName, gotHex string) error {
	for _, line := range strings.Split(manifest, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		if strings.EqualFold(filepath.Base(name), assetName) {
			if !strings.EqualFold(fields[0], gotHex) {
				return fmt.Errorf("SHA-256 verification failed for %s", assetName)
			}
			return nil
		}
	}
	return fmt.Errorf("SHA256SUMS has no entry for %s: refusing update", assetName)
}

// CompareVersions compares dot-separated semver strings (returns >0 if a > b).
func CompareVersions(a, b string) int {
	norm := func(s string) string {
		s = strings.TrimSpace(s)
		s = strings.TrimPrefix(strings.TrimPrefix(s, "v"), "V")
		return strings.Split(s, "+")[0]
	}
	pa := strings.Split(norm(a), ".")
	pb := strings.Split(norm(b), ".")
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		var va, vb int
		if i < len(pa) {
			va, _ = strconv.Atoi(strings.Split(pa[i], "-")[0])
		}
		if i < len(pb) {
			vb, _ = strconv.Atoi(strings.Split(pb[i], "-")[0])
		}
		if va > vb {
			return 1
		}
		if va < vb {
			return -1
		}
	}
	return 0
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func trimNotes(s string) string {
	t := strings.TrimSpace(s)
	if r := []rune(t); len(r) > 500 {
		return string(r[:500]) + "..."
	}
	return t
}

var (
	updateAssetRe = regexp.MustCompile(`^OrbitalAgent(-v[0-9]+(\.[0-9]+)*)?\.exe$`)
	updateVerRe   = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
	updateSHARe   = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
)

func validUpdateManifest(m updateManifest) bool {
	return updateVerRe.MatchString(m.Version) && updateAssetRe.MatchString(m.Asset) &&
		updateSHARe.MatchString(m.SHA256) && m.Size > 0 && m.Size <= 300<<20
}

// FreeSpaceBytes reports available bytes on the filesystem holding dir.
func FreeSpaceBytes(dir string) (int64, error) { return freeSpaceBytes(dir) }
