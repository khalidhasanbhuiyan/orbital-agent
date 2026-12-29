package brainpkg

// Brain v6 (gguf-llm format): a ~1.1 GB GGUF language-model brain
// delivered through the same one-click Brain Update channel.
// Safety invariants, same as the legacy package path:
//   - format-aware size cap (2 GiB gguf only; legacy stays 64 MiB)
//   - resumable Range download into a .part file outside the
//     install folder (config/brains), kept across failures
//   - disk-space check before downloading
//   - SHA-256 verified (streamed + final re-hash of the exact file
//     renamed into place); a failed hash never replaces the
//     working brain
//   - atomic rename into place; the previous (v5) brain package is
//     left untouched, so rollback is instant and reversible
//   - GGUF magic checked before activation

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
	"strings"

	"orbital-agent/internal/updater"
)

const (
	// FormatGGUF is the Brain v6+ manifest format value.
	FormatGGUF          = "gguf-llm"
	maxGGUFBrainSize    = 2 << 30 // 2 GiB, gguf format only
	ggufBrainFile       = "orbital-brain.gguf"
	ggufBrainMetaFile   = "orbital-brain-gguf.json"
	ggufBrainPartSuffix = ".part"
)

// GGUFBrainMeta is the sidecar recording which GGUF brain is active.
type GGUFBrainMeta struct {
	Version string `json:"version"`
	Asset   string `json:"asset"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
	Format  string `json:"format"`
	Params  string `json:"params,omitempty"`
	Quant   string `json:"quant,omitempty"`
}

func (m *Manager) ggufBrainPath() string {
	return filepath.Join(m.brainDir(), ggufBrainFile)
}
func (m *Manager) ggufMetaPath() string {
	return filepath.Join(m.brainDir(), ggufBrainMetaFile)
}
func (m *Manager) ggufMetaPrevPath() string {
	return filepath.Join(m.brainDir(), ggufBrainMetaFile+".prev")
}

// ActiveGGUFBrain returns the active GGUF brain meta + file path.
// ok=false when no GGUF brain is installed/active (v5 path runs).
func (m *Manager) ActiveGGUFBrain() (GGUFBrainMeta, string, bool) {
	data, err := os.ReadFile(m.ggufMetaPath())
	if err != nil {
		return GGUFBrainMeta{}, "", false
	}
	var meta GGUFBrainMeta
	if json.Unmarshal(data, &meta) != nil || meta.Version == "" {
		return GGUFBrainMeta{}, "", false
	}
	fi, err := os.Stat(m.ggufBrainPath())
	if err != nil || fi.Size() == 0 || (meta.Size > 0 && fi.Size() != meta.Size) || !hasGGUFMagic(m.ggufBrainPath()) {
		return GGUFBrainMeta{}, "", false
	}
	return meta, m.ggufBrainPath(), true
}

// brainDownloadCap is format-aware: only a gguf-llm manifest may
// exceed the legacy 64 MiB cap, and never beyond 2 GiB.
func brainDownloadCap(mf BrainUpdateManifest) int64 {
	if mf.Format == FormatGGUF {
		return maxGGUFBrainSize
	}
	return maxBrainDownload
}

func hasGGUFMagic(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return false
	}
	return string(magic[:]) == "GGUF"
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

// applyGGUFBrainUpdate downloads (resumably), verifies and installs
// a gguf-llm brain. The legacy managed package (v5) is untouched.
func (m *Manager) applyGGUFBrainUpdate(mf BrainUpdateManifest, base string) (BrainUpdateStatus, error) {
	if err := os.MkdirAll(m.brainDir(), 0o700); err != nil {
		return BrainUpdateStatus{}, err
	}
	dest := m.ggufBrainPath()
	part := dest + ggufBrainPartSuffix

	// Already have the exact file (re-enable after rollback, or a
	// previous run finished downloading): verify, skip download.
	needDownload := true
	if fi, err := os.Stat(dest); err == nil && fi.Size() == mf.Size && hasGGUFMagic(dest) {
		if sum, err := hashFile(dest); err == nil &&
			strings.EqualFold(sum, mf.SHA256) {
			needDownload = false
		}
	}

	if needDownload {
		// Disk check: the download plus headroom must fit.
		if free, err := updater.FreeSpaceBytes(m.brainDir()); err == nil {
			var have int64
			if fi, err := os.Stat(part); err == nil {
				have = fi.Size()
			}
			headroom := int64(256 << 20)
			if mf.Size < headroom {
				headroom = mf.Size
			}
			if free < (mf.Size-have)+headroom {
				return BrainUpdateStatus{}, errors.New(
					"ব্রেনের জন্য জায়গা কম / not enough free space for the brain download")
			}
		}
		if err := m.downloadGGUFResumable(mf, base, part); err != nil {
			return BrainUpdateStatus{}, err
		}
		setBrainProgress("verifying", 40)
		sum, err := hashFile(part)
		if err != nil || !strings.EqualFold(sum, mf.SHA256) {
			// Corrupt bytes can never resume into a good file.
			os.Remove(part)
			return BrainUpdateStatus{}, errors.New(
				"ব্রেন যাচাই ব্যর্থ, ইনস্টল হয়নি / brain verification failed, not installed")
		}
		if !hasGGUFMagic(part) {
			os.Remove(part)
			return BrainUpdateStatus{}, errors.New(
				"ব্রেন প্যাকেজ ঠিক নয়, ইনস্টল হয়নি / brain package invalid, not installed")
		}
		setBrainProgress("installing", 70)
		// Atomic install: rename the verified .part into place.
		// Any previous GGUF file is replaced only now, after
		// verification; the v5 package is never touched.
		if err := os.Rename(part, dest); err != nil {
			return BrainUpdateStatus{}, err
		}
		// Final TOCTOU check on the exact installed file.
		if sum, err := hashFile(dest); err != nil ||
			!strings.EqualFold(sum, mf.SHA256) {
			return BrainUpdateStatus{}, errors.New(
				"ব্রেন যাচাই ব্যর্থ (ফাইল বদলেছে), চালু হয়নি / brain file changed after verification, not activated")
		}
	}

	setBrainProgress("installing", 90)
	meta := GGUFBrainMeta{
		Version: mf.Version, Asset: mf.Asset, Size: mf.Size,
		SHA256: strings.ToLower(mf.SHA256), Format: mf.Format,
		Params: mf.Params, Quant: mf.Quant,
	}
	data, err := json.Marshal(meta)
	if err != nil {
		return BrainUpdateStatus{}, err
	}
	tmpMeta := m.ggufMetaPath() + ".tmp"
	if err := os.WriteFile(tmpMeta, data, 0o600); err != nil {
		return BrainUpdateStatus{}, err
	}
	if err := os.Rename(tmpMeta, m.ggufMetaPath()); err != nil {
		os.Remove(tmpMeta)
		return BrainUpdateStatus{}, err
	}
	os.Remove(m.ggufMetaPrevPath())
	setBrainProgress("done", 100)
	st := m.LocalBrainStatus()
	st.State, st.LatestVersion = "up_to_date", mf.Version
	st.Message = "Brain updated to v" + mf.Version + ". This is the latest."
	st.MessageBN = "ব্রেন v" + mf.Version + "-এ আপডেট হয়েছে। এটাই সবচেয়ে নতুন।"
	return st, nil
}

// downloadGGUFResumable fetches mf.Asset into part, resuming a
// previous partial download with a Range request. The .part file
// survives failures so the next Brain Update click continues
// instead of restarting a ~1.1 GB download.
func (m *Manager) downloadGGUFResumable(mf BrainUpdateManifest, base, part string) error {
	downloadURL := base + mf.Asset
	if strings.HasPrefix(mf.URL, "https://github.com/khalidhasanbhuiyan/") {
		downloadURL = mf.URL
	}
	var have int64
	if fi, err := os.Stat(part); err == nil {
		have = fi.Size()
		if have > mf.Size || (have > 0 && !hasGGUFMagic(part)) {
			os.Remove(part) // cannot be this brain
			have = 0
		}
	}
	if have == mf.Size && mf.Size > 0 {
		return nil // complete .part from a crashed run
	}
	client := httpsClient(0) // no total timeout: large file, progress shown
	req, err := http.NewRequest(http.MethodGet, downloadURL, nil)
	if err != nil {
		return err
	}
	if have > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("ব্রেন ডাউনলোড হয়নি, আবার চেষ্টা করলে যেখান থেকে থেমেছিল সেখান থেকে হবে / brain download failed; retry resumes where it stopped")
	}
	defer resp.Body.Close()
	appendMode := false
	switch {
	case resp.StatusCode == http.StatusPartialContent && have > 0:
		if !contentRangeStartsAt(resp.Header.Get("Content-Range"), have) {
			return errors.New("brain download resume refused by server; retry")
		}
		appendMode = true
	case resp.StatusCode == http.StatusOK:
		have = 0 // server ignored Range: restart cleanly
	default:
		return fmt.Errorf("brain download HTTP %d", resp.StatusCode)
	}
	flags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	if appendMode {
		flags = os.O_CREATE | os.O_WRONLY | os.O_APPEND
	}
	f, err := os.OpenFile(part, flags, 0o600)
	if err != nil {
		return err
	}
	setBrainProgressBytes("downloading", 0, have, mf.Size)
	copied := have
	src := io.TeeReader(io.LimitReader(resp.Body, mf.Size-have+1),
		writerFunc(func(b []byte) (int, error) {
			copied += int64(len(b))
			setBrainProgressBytes("downloading", 0, copied, mf.Size)
			return len(b), nil
		}))
	n, copyErr := io.Copy(f, src)
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil || have+n != mf.Size {
		// Keep .part: next click resumes.
		return errors.New("ব্রেন ডাউনলোড অসম্পূর্ণ, আবার চেষ্টা করলে যেখান থেকে থেমেছিল সেখান থেকে হবে / brain download incomplete; retry resumes where it stopped")
	}
	return nil
}

// rollbackGGUFBrain deactivates the GGUF brain, returning to the
// previous (v5) brain instantly. The GGUF file stays on disk, so
// updating again re-activates without re-downloading.
func (m *Manager) rollbackGGUFBrain() (BrainUpdateStatus, error) {
	if _, _, ok := m.ActiveGGUFBrain(); !ok {
		return BrainUpdateStatus{}, errors.New("no gguf brain active")
	}
	os.Remove(m.ggufMetaPrevPath())
	if err := os.Rename(m.ggufMetaPath(), m.ggufMetaPrevPath()); err != nil {
		return BrainUpdateStatus{}, err
	}
	st := m.LocalBrainStatus()
	st.Message = "Rolled back to brain v" + st.CurrentVersion + "."
	st.MessageBN = "আগের ব্রেনে ফিরে গেছে (v" + st.CurrentVersion + ")।"
	return st, nil
}

// contentRangeStartsAt parses "bytes <start>-<end>/<total>".
func contentRangeStartsAt(v string, start int64) bool {
	v = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(v), "bytes "))
	dash := strings.Index(v, "-")
	if dash <= 0 {
		return false
	}
	var got int64
	if _, err := fmt.Sscanf(v[:dash], "%d", &got); err != nil {
		return false
	}
	return got == start
}
