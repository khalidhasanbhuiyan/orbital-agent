package brainpkg

// Brain update channel (v5.1): separate from the app update. The brain
// manifest (brain-update.json) ships as a GitHub release asset next to
// update.json; the package asset downloads to the hidden config dir,
// SHA-256 verified, previous brain kept for one-tap rollback.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"orbital-agent/internal/config"
	"orbital-agent/internal/updater"
)

// BuiltinBrainVersion is the brain embedded in the exe (Brain v3).
const BuiltinBrainVersion = "5.0.0" // v7.13: Brain v5 embedded/bundled

const maxBrainDownload = 64 << 20

type BrainUpdateManifest struct {
	Version string `json:"version"`
	Asset   string `json:"asset"`
	URL     string `json:"url,omitempty"` // brain repo manifest form (v7.13 fix)
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
	Notes   string `json:"notes"`
	// Brain v6+: "gguf-llm" for a GGUF language-model brain.
	// Empty = legacy .orbitalbrain package (64 MiB cap).
	Format        string `json:"format,omitempty"`
	MinAppVersion string `json:"minAppVersion,omitempty"`
	Params        string `json:"params,omitempty"`
	Quant         string `json:"quant,omitempty"`
}

type BrainUpdateStatus struct {
	CurrentVersion  string `json:"currentVersion"`
	LatestVersion   string `json:"latestVersion,omitempty"`
	Available       bool   `json:"available"`
	State           string `json:"state"` // available|up_to_date|error
	Notes           string `json:"notes,omitempty"`
	AssetSize       int64  `json:"assetSize,omitempty"`
	CanRollback     bool   `json:"canRollback"`
	Phase           string `json:"phase,omitempty"` // checking|downloading|verifying|installing|done|error
	Percent         int    `json:"percent"`
	DownloadPercent int    `json:"downloadPercent"`
	InstallPercent  int    `json:"installPercent"`
	DownloadedBytes int64  `json:"downloadedBytes"`
	TotalBytes      int64  `json:"totalBytes"`
	Message         string `json:"message"`
	MessageBN       string `json:"messageBn"`
}

// One-click update progress (single app manager; polled by UI).
type brainProg struct {
	phase                                    string
	percent, downloadPercent, installPercent int
	downloaded, total                        int64
}

var brainProgMu sync.Mutex
var brainProgState brainProg

// brainUpdateMu single-flights Apply/Rollback: concurrent clicks
// must not race the same .part / managed / prev files.
var brainUpdateMu sync.Mutex

func setBrainProgress(phase string, pct int) { setBrainProgressBytes(phase, pct, -1, -1) }
func setBrainProgressBytes(phase string, pct int, downloaded, total int64) {
	if pct > 100 {
		pct = 100
	}
	if pct < 0 {
		pct = 0
	}
	brainProgMu.Lock()
	defer brainProgMu.Unlock()
	n := brainProgState
	n.phase, n.percent = phase, pct
	if downloaded >= 0 {
		n.downloaded = downloaded
	}
	if total >= 0 {
		n.total = total
	}
	switch phase {
	case "error":
		n.downloadPercent, n.installPercent = 0, 0
	case "checking":
		n.downloadPercent, n.installPercent, n.downloaded, n.total = 0, 0, 0, 0
	case "downloading":
		n.installPercent = 0
		if n.total > 0 {
			n.downloadPercent = int(n.downloaded * 100 / n.total)
			if n.downloadPercent > 100 {
				n.downloadPercent = 100
			}
		} else {
			n.downloadPercent = pct
		}
		n.percent = n.downloadPercent
	case "verifying", "installing":
		n.downloadPercent = 100
		n.installPercent = pct
		if n.total > 0 {
			n.downloaded = n.total
		}
	case "done":
		n.percent, n.downloadPercent, n.installPercent = 100, 100, 100
		if n.total > 0 {
			n.downloaded = n.total
		}
	}
	brainProgState = n
}
func brainProgress() (string, int) { s := brainProgressState(); return s.phase, s.percent }
func brainProgressState() brainProg {
	brainProgMu.Lock()
	defer brainProgMu.Unlock()
	return brainProgState
}

// Test seams.
var BrainManifestURLForTest, BrainAssetBaseForTest string

func (m *Manager) brainDir() string {
	return filepath.Join(filepath.Dir(m.path), "brains")
}

// ManagedBrainPath is the installed legacy (v5) brain package path,
// kept for the v6 wrong-trigger gate and rollback.
func (m *Manager) ManagedBrainPath() string { return m.managedBrainPath() }

func (m *Manager) managedBrainPath() string {
	return filepath.Join(m.brainDir(), "orbital-brain.orbitalbrain")
}
func (m *Manager) prevBrainPath() string {
	return filepath.Join(m.brainDir(), "orbital-brain.prev.orbitalbrain")
}

// InstalledBrainVersion: managed package version, else built-in.
func (m *Manager) InstalledBrainVersion() string {
	if meta, _, ok := m.ActiveGGUFBrain(); ok {
		return meta.Version
	}
	if e, err := Inspect(m.managedBrainPath()); err == nil && e.Manifest.Version != "" {
		return e.Manifest.Version
	}
	return BuiltinBrainVersion
}

func compareSemver(a, b string) int {
	pa, pb := strings.Split(strings.TrimPrefix(a, "v"), "."), strings.Split(strings.TrimPrefix(b, "v"), ".")
	for i := 0; i < 3; i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

// httpsClient refuses non-HTTPS redirects (v7.0 audit S6): the brain
// manifest/asset URLs are https://github.com, but Go's default client
// would happily follow a redirect down to plain http. Test seams
// (httptest http servers) are the only exception.
func httpsClient(timeout time.Duration) *http.Client {
	allowHTTP := BrainManifestURLForTest != "" || BrainAssetBaseForTest != ""
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != "https" && !allowHTTP {
				return errors.New("brain update refused: non-HTTPS redirect")
			}
			return nil
		},
	}
}

func fetchBrainManifest() (*BrainUpdateManifest, string, error) {
	slugs := updater.RepoSlugs()
	if len(slugs) == 0 {
		return nil, "", errors.New("not_configured")
	}
	// v5.5: main account only — orbital-brain first, then the main
	// orbital-agent release (brain assets ship there too).
	var bases []string
	for _, slug := range slugs {
		owner := strings.SplitN(slug, "/", 2)[0]
		bases = append(bases, "https://github.com/"+owner+"/orbital-brain/releases/latest/download/")
	}
	for _, slug := range slugs {
		bases = append(bases, "https://github.com/"+slug+"/releases/latest/download/")
	}
	client := httpsClient(20 * time.Second)
	var resp *http.Response
	var err error
	base := bases[0]
	if BrainManifestURLForTest != "" {
		if BrainAssetBaseForTest != "" {
			base = BrainAssetBaseForTest
		}
		resp, err = client.Get(BrainManifestURLForTest)
	} else {
		for _, b := range bases {
			base = b
			resp, err = client.Get(base + "brain-update.json?t=" + strconv.FormatInt(time.Now().Unix(), 10))
			if err == nil && resp.StatusCode == 200 {
				break
			}
			if resp != nil {
				resp.Body.Close()
				resp = nil
			}
		}
	}
	if err != nil {
		return nil, "", err
	}
	if resp == nil {
		return nil, "", errors.New("brain manifest unavailable")
	}
	// v7.13: try every base; a 200 with invalid/other-format
	// manifest (brain repo used url not asset) must fall through
	// to the app release manifest instead of failing Brain Update.
	try := func(r *http.Response, b string) (*BrainUpdateManifest, bool) {
		defer r.Body.Close()
		if r.StatusCode != 200 {
			return nil, false
		}
		var mf BrainUpdateManifest
		if json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&mf) != nil {
			return nil, false
		}
		if mf.Asset == "" && mf.URL != "" {
			mf.Asset = mf.URL[strings.LastIndex(mf.URL, "/")+1:]
		}
		if !validBrainManifest(mf) {
			return nil, false
		}
		return &mf, true
	}
	if BrainManifestURLForTest != "" {
		if mf, ok := try(resp, base); ok {
			return mf, base, nil
		}
		return nil, "", errors.New("brain manifest invalid")
	}
	// resp currently holds first successful HTTP response; re-walk
	// bases cleanly so invalid manifests fall through.
	if resp != nil {
		resp.Body.Close()
	}
	for _, b := range bases {
		r, e := client.Get(b + "brain-update.json?t=" + strconv.FormatInt(time.Now().Unix(), 10))
		if e != nil {
			continue
		}
		if mf, ok := try(r, b); ok {
			return mf, b, nil
		}
	}
	return nil, "", errors.New("brain manifest invalid/unavailable")
}

// LocalBrainStatus reports installed version + rollback availability
// without any network call (bootstrap / current-version display).
func (m *Manager) LocalBrainStatus() BrainUpdateStatus {
	cur := m.InstalledBrainVersion()
	_, prevErr := os.Stat(m.prevBrainPath())
	_, _, ggufActive := m.ActiveGGUFBrain()
	bp := brainProgressState()
	return BrainUpdateStatus{
		CurrentVersion: cur, CanRollback: prevErr == nil || ggufActive, State: "idle",
		Phase: bp.phase, Percent: bp.percent, DownloadPercent: bp.downloadPercent,
		InstallPercent: bp.installPercent, DownloadedBytes: bp.downloaded, TotalBytes: bp.total,
		Message:   "Brain updates separately from the app.",
		MessageBN: "ব্রেন অ্যাপ থেকে আলাদাভাবে আপডেট হয়।",
	}
}

func sha256sum(b []byte) []byte { h := sha256.Sum256(b); return h[:] }

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

// CheckBrainUpdate never reports up_to_date on error.
func (m *Manager) CheckBrainUpdate() BrainUpdateStatus {
	if p := brainProgressState(); p.phase == "" || p.phase == "idle" ||
		p.phase == "error" || p.phase == "done" {
		setBrainProgress("checking", 0)
		defer func() {
			if brainProgressState().phase == "checking" {
				setBrainProgress("idle", 0)
			}
		}()
	}
	cur := m.InstalledBrainVersion()
	_, prevErr := os.Stat(m.prevBrainPath())
	_, _, ggufActive := m.ActiveGGUFBrain()
	st := BrainUpdateStatus{CurrentVersion: cur, CanRollback: prevErr == nil || ggufActive}
	mf, _, err := fetchBrainManifest()
	if err != nil {
		st.State = "error"
		st.Message = "Brain update check failed. Please try again later."
		st.MessageBN = "ব্রেন আপডেট দেখা যায়নি। পরে আবার চেষ্টা করুন।"
		return st
	}
	st.LatestVersion, st.Notes, st.AssetSize = mf.Version, mf.Notes, mf.Size
	if mf.MinAppVersion != "" && compareSemver(mf.MinAppVersion, config.Version) > 0 &&
		compareSemver(mf.Version, cur) > 0 {
		st.State = "error"
		st.Message = "Update Orbital first, then the brain (needs Orbital v" + mf.MinAppVersion + ")."
		st.MessageBN = "আগে Orbital আপডেট করুন, তারপর ব্রেন (Orbital v" + mf.MinAppVersion + " লাগবে)।"
		return st
	}
	if compareSemver(mf.Version, cur) > 0 {
		st.Available, st.State = true, "available"
		st.Message = "New brain v" + mf.Version + " is ready."
		st.MessageBN = "নতুন ব্রেন v" + mf.Version + " প্রস্তুত।"
	} else {
		st.State = "up_to_date"
		st.Message = "Brain is already the latest (v" + cur + ")."
		st.MessageBN = "ব্রেন আগেই সবচেয়ে নতুন (v" + cur + ")।"
	}
	return st
}

// ApplyBrainUpdate downloads, verifies hash + package manifest, keeps
// the previous brain for rollback, installs atomically, registers and
// selects it. Explicit button click is the consent; no Stop-latch gate.
// UpdateBrain is the one-click flow (v5.5): check latest, download
// with progress, verify SHA-256, auto-install/select, then confirm
// latest — or confirm already-latest. Errors are plain and never
// reported as up to date.
func (m *Manager) UpdateBrain() (BrainUpdateStatus, error) {
	st, err := m.ApplyBrainUpdate()
	if err != nil {
		setBrainProgress("error", 0)
		if st.State == "" || st.State == "up_to_date" {
			st = m.LocalBrainStatus()
			st.State = "error"
		}
		st.Phase = "error"
		if st.Message == "" || st.State == "error" {
			st.Message = "Brain update failed. Please try again."
			st.MessageBN = "ব্রেন আপডেট হয়নি। আবার চেষ্টা করুন।"
		}
		return st, err
	}
	return st, nil
}

func (m *Manager) ApplyBrainUpdate() (BrainUpdateStatus, error) {
	if !brainUpdateMu.TryLock() {
		return m.LocalBrainStatus(), errors.New("brain update already running / ব্রেন আপডেট চলছে")
	}
	defer brainUpdateMu.Unlock()
	setBrainProgress("checking", 0)
	mf, base, err := fetchBrainManifest()
	if err != nil {
		return m.CheckBrainUpdate(), errors.New("ব্রেন আপডেট পাওয়া যায়নি / brain update unavailable")
	}
	if compareSemver(mf.Version, m.InstalledBrainVersion()) <= 0 {
		setBrainProgress("done", 100)
		return m.CheckBrainUpdate(), nil
	}
	if mf.MinAppVersion != "" &&
		compareSemver(mf.MinAppVersion, config.Version) > 0 {
		return BrainUpdateStatus{}, errors.New(
			"আগে Orbital আপডেট করুন, তারপর ব্রেন / update Orbital first, then the brain")
	}
	if mf.Format == FormatGGUF {
		return m.applyGGUFBrainUpdate(*mf, base)
	}
	if err := os.MkdirAll(m.brainDir(), 0o700); err != nil {
		return BrainUpdateStatus{}, err
	}
	client := httpsClient(300 * time.Second)
	downloadURL := base + mf.Asset
	if strings.HasPrefix(mf.URL, "https://github.com/khalidhasanbhuiyan/") {
		downloadURL = mf.URL
	}
	resp, err := client.Get(downloadURL)
	if err != nil {
		return BrainUpdateStatus{}, errors.New("ব্রেন ডাউনলোড হয়নি / brain download failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return BrainUpdateStatus{}, fmt.Errorf("brain download HTTP %d", resp.StatusCode)
	}
	// Unpredictable temp name (v7.0 audit S6): no fixed-name symlink
	// follow / post-verify swap target.
	f, err := os.CreateTemp(m.brainDir(), ".orbital-brain-*.orbitalbrain")
	if err != nil {
		return BrainUpdateStatus{}, err
	}
	tmp := f.Name()
	h := sha256.New()
	setBrainProgressBytes("downloading", 0, 0, max(mf.Size, resp.ContentLength))
	var copied int64
	src := io.TeeReader(io.LimitReader(resp.Body, maxBrainDownload+1), writerFunc(func(b []byte) (int, error) {
		copied += int64(len(b))
		setBrainProgressBytes("downloading", 0, copied, max(mf.Size, resp.ContentLength))
		return len(b), nil
	}))
	n, err := io.Copy(io.MultiWriter(f, h), src)
	f.Close()
	if err != nil || n > maxBrainDownload {
		os.Remove(tmp)
		return BrainUpdateStatus{}, errors.New("ব্রেন ডাউনলোড অসম্পূর্ণ / brain download incomplete")
	}
	if mf.Size > 0 && n != mf.Size {
		os.Remove(tmp)
		return BrainUpdateStatus{}, errors.New("ব্রেনের সাইজ মেলেনি / brain size mismatch")
	}
	setBrainProgress("verifying", 20)
	if hex.EncodeToString(h.Sum(nil)) != strings.ToLower(mf.SHA256) {
		os.Remove(tmp)
		return BrainUpdateStatus{}, errors.New("ব্রেন যাচাই ব্যর্থ (SHA মেলেনি), ইনস্টল হয়নি / brain hash mismatch, not installed")
	}
	setBrainProgress("verifying", 40)
	entry, err := Inspect(tmp)
	if err != nil || compareSemver(entry.Manifest.Version, mf.Version) != 0 {
		os.Remove(tmp)
		return BrainUpdateStatus{}, errors.New("ব্রেন প্যাকেজ ঠিক নয়, ইনস্টল হয়নি / brain package invalid, not installed")
	}
	// Final TOCTOU check: re-hash the exact file about to be renamed
	// into place against the manifest hash.
	if data, err := os.ReadFile(tmp); err != nil ||
		hex.EncodeToString(sha256sum(data)) != strings.ToLower(mf.SHA256) {
		os.Remove(tmp)
		return BrainUpdateStatus{}, errors.New("ব্রেন যাচাই ব্যর্থ (ফাইল বদলেছে), ইনস্টল হয়নি / brain file changed after verification, not installed")
	}
	setBrainProgress("installing", 60)
	// Keep previous for rollback, then atomic install.
	if _, err := os.Stat(m.managedBrainPath()); err == nil {
		if err := os.Rename(m.managedBrainPath(), m.prevBrainPath()); err != nil {
			os.Remove(tmp)
			return BrainUpdateStatus{}, err
		}
	}
	if err := os.Rename(tmp, m.managedBrainPath()); err != nil {
		_ = os.Rename(m.prevBrainPath(), m.managedBrainPath()) // restore
		os.Remove(tmp)
		return BrainUpdateStatus{}, err
	}
	setBrainProgress("installing", 85)
	reg, err := m.Add(m.managedBrainPath())
	if err == nil {
		_ = m.Select(reg.ID)
	}
	setBrainProgress("done", 100)
	st := m.LocalBrainStatus()
	st.State, st.LatestVersion = "up_to_date", mf.Version
	st.Message = "Brain updated to v" + mf.Version + ". This is the latest."
	st.MessageBN = "ব্রেন v" + mf.Version + "-এ আপডেট হয়েছে। এটাই সবচেয়ে নতুন।"
	return st, nil
}

// RollbackBrain restores the previous managed brain.
func (m *Manager) RollbackBrain() (BrainUpdateStatus, error) {
	if !brainUpdateMu.TryLock() {
		return m.LocalBrainStatus(), errors.New("brain update already running / ব্রেন আপডেট চলছে")
	}
	defer brainUpdateMu.Unlock()
	if _, _, ok := m.ActiveGGUFBrain(); ok {
		return m.rollbackGGUFBrain()
	}
	if _, err := os.Stat(m.prevBrainPath()); err != nil {
		st := m.LocalBrainStatus()
		st.State, st.Phase = "error", "error"
		st.Message = "No previous brain to go back to."
		st.MessageBN = "ফিরে যাওয়ার মতো আগের ব্রেন নেই।"
		return st, errors.New("no previous brain")
	}
	cur := m.managedBrainPath() + ".swap"
	_ = os.Remove(cur)
	if _, err := os.Stat(m.managedBrainPath()); err == nil {
		if err := os.Rename(m.managedBrainPath(), cur); err != nil {
			return BrainUpdateStatus{}, err
		}
	}
	if err := os.Rename(m.prevBrainPath(), m.managedBrainPath()); err != nil {
		_ = os.Rename(cur, m.managedBrainPath())
		return BrainUpdateStatus{}, err
	}
	_ = os.Rename(cur, m.prevBrainPath()) // rollback is reversible
	if reg, err := m.Add(m.managedBrainPath()); err == nil {
		_ = m.Select(reg.ID)
	}
	st := m.CheckBrainUpdate()
	if st.State == "error" {
		st = m.LocalBrainStatus() // rollback succeeded; only the check failed
	}
	st.MessageBN = "আগের ব্রেনে ফিরে গেছে (v" + st.CurrentVersion + ")।"
	st.Message = "Rolled back to brain v" + st.CurrentVersion + "."
	return st, nil
}

var (
	brainAssetRe = regexp.MustCompile(`^[A-Za-z0-9._-]+\.orbitalbrain$`)
	ggufAssetRe  = regexp.MustCompile(`^[A-Za-z0-9._-]+\.gguf$`)
	semverRe     = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
	hexSHARe     = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
)

func validBrainManifest(mf BrainUpdateManifest) bool {
	if !semverRe.MatchString(mf.Version) || !hexSHARe.MatchString(mf.SHA256) ||
		mf.Size <= 0 || mf.Size > brainDownloadCap(mf) {
		return false
	}
	if mf.MinAppVersion != "" && !semverRe.MatchString(mf.MinAppVersion) {
		return false
	}
	if mf.Format == FormatGGUF {
		return ggufAssetRe.MatchString(mf.Asset)
	}
	return mf.Format == "" && brainAssetRe.MatchString(mf.Asset)
}
