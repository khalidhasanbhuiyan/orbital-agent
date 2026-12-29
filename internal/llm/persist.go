package llm

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// Model persistence (v7.7): a downloaded GGUF is downloaded ONCE.
//
// Canonical home is %LocalAppData%\Orbital\models (engine beside it
// in %LocalAppData%\Orbital\engine) — outside the install dir
// (%LocalAppData%\Programs\OrbitalAgent) and outside the config dir
// (%APPDATA%\OrbitalAgent), so install / update / uninstall /
// reinstall never touch it. The uninstaller only removes the
// install dir unless the user explicitly chooses /REMOVEDATA.
//
// On startup (first manager use) EnsureDiscovered:
//  1. keeps the config-selected model when its file is present and
//     a valid GGUF (catalog files must also match catalog size);
//  2. else auto-selects a valid model already in the canonical dir
//     (fresh config / reinstall: no re-download, no manual pick);
//  3. else copies (never moves/deletes the source) a valid model
//     from a legacy location into the canonical dir in the
//     background, then selects it. Corrupt files are never adopted
//     and never deleted by discovery.
//  4. else restores a legacy .part so Download resumes it.
//
// Loading is lazy for idle RAM: discovery/selection never loads
// weights. The model loads on first chat (ensureLoaded), or via
// Preload only when the Local LLM brain is the selected brain.

type validEntry struct {
	size  int64
	mtime int64
	ok    bool
}

type modelCandidate struct {
	file  string
	path  string
	size  int64
	mtime time.Time
}

// validModelFile reports whether path is an adoptable chat model:
// regular file, >=1MiB, parseable GGUF header, not a vision
// projector, and — for catalog file names — exactly catalog size
// (a truncated catalog download is not a usable model). Results
// are cached by path+size+mtime.
func (m *Manager) validModelFile(path, file string) bool {
	if strings.HasPrefix(strings.ToLower(file), "mmproj") {
		return false
	}
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() || fi.Size() < 1<<20 || fi.Size() > maxModelBytes {
		return false
	}
	for _, e := range Catalog {
		if e.File == file && fi.Size() != e.Size {
			return false
		}
	}
	m.mu.Lock()
	if m.validCache == nil {
		m.validCache = map[string]validEntry{}
	}
	if v, ok := m.validCache[path]; ok && v.size == fi.Size() &&
		v.mtime == fi.ModTime().UnixNano() {
		m.mu.Unlock()
		return v.ok
	}
	m.mu.Unlock()
	meta, err := parseGGUF(path)
	ok := err == nil && meta.Architecture != "clip"
	m.mu.Lock()
	m.validCache[path] = validEntry{size: fi.Size(),
		mtime: fi.ModTime().UnixNano(), ok: ok}
	m.mu.Unlock()
	return ok
}

// UsableSelectedFile is the selected model only when its file is
// actually present and valid; "" otherwise (missing/corrupt config
// selection must never read as "ready").
func (m *Manager) UsableSelectedFile() string {
	sel := m.SelectedFile()
	if sel == "" {
		return ""
	}
	if m.validModelFile(filepath.Join(m.ModelsDir(), sel), sel) {
		return sel
	}
	return ""
}

// HasUsableModel: discovery + a valid selected model exists.
func (m *Manager) HasUsableModel() bool {
	m.EnsureDiscovered()
	return m.UsableSelectedFile() != ""
}

// RestoringFile names a model currently being copied from a legacy
// location on this PC (no download involved), or "".
func (m *Manager) RestoringFile() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.migrating
}

// legacyModelDirs: places older/manual installs may have put
// models. Only Orbital-owned folders are scanned — never a whole
// Documents/Downloads tree.
func (m *Manager) legacyModelDirs() []string {
	if m.legacyDirs != nil {
		return append([]string(nil), m.legacyDirs...)
	}
	var dirs []string
	add := func(parts ...string) {
		for _, p := range parts {
			if p == "" {
				return
			}
		}
		dirs = append(dirs, filepath.Join(parts...))
	}
	if runtime.GOOS == "windows" {
		appData := os.Getenv("APPDATA")
		local := os.Getenv("LOCALAPPDATA")
		profile := os.Getenv("USERPROFILE")
		add(appData, "Orbital", "models")
		add(appData, "OrbitalAgent", "models")
		add(local, "OrbitalAgent", "models")
		add(local, "Programs", "OrbitalAgent", "models") // install dir
		add(profile, "Documents", "Orbital", "models")
		add(profile, "Documents", "OrbitalAgent", "models")
	} else {
		cfg := os.Getenv("XDG_CONFIG_HOME")
		home, _ := os.UserHomeDir()
		if cfg == "" && home != "" {
			cfg = filepath.Join(home, ".config")
		}
		add(cfg, "Orbital", "models")
		add(cfg, "OrbitalAgent", "models")
		add(home, ".local", "share", "OrbitalAgent", "models")
		add(home, "Documents", "Orbital", "models")
		add(home, "Documents", "OrbitalAgent", "models")
	}
	if exe, err := os.Executable(); err == nil {
		add(filepath.Dir(exe), "models")
	}
	// Dedupe and drop the canonical dir itself.
	canon := filepath.Clean(m.ModelsDir())
	seen := map[string]bool{}
	var out []string
	for _, d := range dirs {
		c := filepath.Clean(d)
		key := c
		if runtime.GOOS == "windows" {
			key = strings.ToLower(c)
		}
		if seen[key] || c == canon ||
			(runtime.GOOS == "windows" && strings.EqualFold(c, canon)) {
			continue
		}
		seen[key] = true
		out = append(out, c)
	}
	return out
}

func (m *Manager) scanUsable(dir string) []modelCandidate {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []modelCandidate
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(name), ".gguf") {
			continue
		}
		p := filepath.Join(dir, name)
		if !m.validModelFile(p, name) {
			continue // corrupt/truncated: not adopted, left alone
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, modelCandidate{file: name, path: p,
			size: fi.Size(), mtime: fi.ModTime()})
	}
	return out
}

// pickCandidate: config-selected name first, then catalog models
// that fit this machine (largest good/tight fit), then most
// recently modified.
func (m *Manager) pickCandidate(cands []modelCandidate) (modelCandidate, bool) {
	if len(cands) == 0 {
		return modelCandidate{}, false
	}
	sel := m.SelectedFile()
	rank := func(c modelCandidate) int {
		if sel != "" && c.file == sel {
			return 1000
		}
		for _, e := range Catalog {
			if e.File == c.file {
				switch fitFor(e, m.totalRAMGB) {
				case "good":
					return 800
				case "tight":
					return 700
				default:
					return 600
				}
			}
		}
		return 100
	}
	sort.Slice(cands, func(i, j int) bool {
		ri, rj := rank(cands[i]), rank(cands[j])
		if ri != rj {
			return ri > rj
		}
		if ri >= 600 && cands[i].size != cands[j].size {
			return cands[i].size > cands[j].size
		}
		if !cands[i].mtime.Equal(cands[j].mtime) {
			return cands[i].mtime.After(cands[j].mtime)
		}
		return cands[i].file < cands[j].file
	})
	return cands[0], true
}

// EnsureDiscovered auto-detects/auto-selects an existing model
// (see package note above). Cheap when a usable model is already
// selected; legacy migration copies run in the background so the
// first status/selector call after a reinstall never blocks on a
// multi-GB copy. Safe to call on every status/selector poll: a
// model copied into the canonical dir while Orbital runs is
// picked up, and a failed migration is not retried in a loop.
func (m *Manager) EnsureDiscovered() {
	m.discoverMu.Lock()
	defer m.discoverMu.Unlock()
	m.discoverLocked(true)
}

// discoverSync is EnsureDiscovered with inline migration (tests).
func (m *Manager) discoverSync() {
	m.discoverMu.Lock()
	defer m.discoverMu.Unlock()
	m.discoverLocked(false)
}

func (m *Manager) discoverLocked(async bool) {
	if m.RestoringFile() != "" {
		return
	}
	if usable := m.UsableSelectedFile(); usable != "" {
		// Normalise a legacy full-path selection to the file name
		// so it keeps resolving inside the canonical dir.
		if m.store != nil && m.store.Get().LLMModelFile != usable {
			_ = m.setSelected(usable)
		}
		return
	}
	_ = m.ensureDirs()
	if cand, ok := m.pickCandidate(m.scanUsable(m.ModelsDir())); ok {
		_ = m.setSelected(cand.file)
		return
	}
	// Legacy finals: copy the best valid one into canonical.
	var legacy []modelCandidate
	for _, dir := range m.legacyModelDirs() {
		legacy = append(legacy, m.scanUsable(dir)...)
	}
	m.mu.Lock()
	if m.migrateTried == nil {
		m.migrateTried = map[string]bool{}
	}
	var fresh []modelCandidate
	for _, c := range legacy {
		if !m.migrateTried[c.path] {
			fresh = append(fresh, c)
		}
	}
	m.mu.Unlock()
	if cand, ok := m.pickCandidate(fresh); ok {
		m.mu.Lock()
		m.migrateTried[cand.path] = true
		m.migrating = cand.file
		m.mu.Unlock()
		run := func() {
			err := m.migrateCopy(cand)
			m.mu.Lock()
			m.migrating = ""
			m.mu.Unlock()
			if err == nil && m.UsableSelectedFile() == "" {
				// Don't override a selection made while copying.
				_ = m.setSelected(cand.file)
			}
		}
		if async {
			go run()
		} else {
			run()
		}
		return
	}
	// No complete legacy model: restore a legacy .part (catalog or
	// selected name only) so Download resumes instead of restarting.
	m.restoreLegacyPartLocked(async)
}

func (m *Manager) restoreLegacyPartLocked(async bool) {
	sel := m.SelectedFile()
	want := map[string]int64{} // file -> expected size (0 = unknown)
	for _, e := range Catalog {
		want[e.File] = e.Size
	}
	if sel != "" {
		if _, ok := want[sel]; !ok {
			want[sel] = 0
		}
	}
	for _, dir := range m.legacyModelDirs() {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".gguf"+downloadSuffix) {
				continue
			}
			file := strings.TrimSuffix(name, downloadSuffix)
			exp, ok := want[file]
			if !ok {
				continue
			}
			src := filepath.Join(dir, name)
			fi, err := e.Info()
			if err != nil || fi.Size() <= 0 || (exp > 0 && fi.Size() > exp) {
				continue
			}
			dest := filepath.Join(m.ModelsDir(), name)
			if cur, err := os.Stat(dest); err == nil && cur.Size() >= fi.Size() {
				continue // canonical partial is at least as far along
			}
			m.mu.Lock()
			if m.migrateTried[src] {
				m.mu.Unlock()
				continue
			}
			m.migrateTried[src] = true
			m.migrating = file
			m.mu.Unlock()
			run := func() {
				_ = copyFileAtomic(src, dest, maxModelBytes)
				m.mu.Lock()
				m.migrating = ""
				m.mu.Unlock()
			}
			if async {
				go run()
			} else {
				run()
			}
			return
		}
	}
}

// migrateCopy copies a legacy model into the canonical dir. The
// source is left untouched (copy, not move): if anything fails the
// user's only copy is still where it was.
func (m *Manager) migrateCopy(cand modelCandidate) error {
	if err := m.ensureDirs(); err != nil {
		return err
	}
	dest := filepath.Join(m.ModelsDir(), cand.file)
	if m.validModelFile(dest, cand.file) {
		return nil
	}
	if err := copyFileAtomic(cand.path, dest, maxModelBytes); err != nil {
		return err
	}
	if !m.validModelFile(dest, cand.file) {
		_ = os.Remove(dest)
		return os.ErrInvalid
	}
	_ = os.Chtimes(dest, cand.mtime, cand.mtime)
	return nil
}

// copyFileAtomic copies via a .migrating temp file in the dest dir,
// then renames. A crash mid-copy never leaves a truncated file
// under the real model name.
func copyFileAtomic(src, dest string, limit int64) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dest + ".migrating"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	n, err := copyLimited(out, in, limit)
	if err == nil && n > limit {
		err = os.ErrInvalid
	}
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = os.Remove(dest) // Windows rename cannot replace
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// PartialDownloads lists resumable .part files in the canonical
// dir (UI: "tap Download to resume", never a silent restart).
func (m *Manager) PartialDownloads() []map[string]any {
	entries, _ := os.ReadDir(m.ModelsDir())
	out := []map[string]any{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".gguf"+downloadSuffix) {
			continue
		}
		fi, err := e.Info()
		if err != nil || fi.Size() <= 0 {
			continue
		}
		file := strings.TrimSuffix(name, downloadSuffix)
		var total int64
		for _, c := range Catalog {
			if c.File == file {
				total = c.Size
			}
		}
		out = append(out, map[string]any{"file": file,
			"bytesDone": fi.Size(), "bytesTotal": total})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i]["file"].(string) < out[j]["file"].(string)
	})
	return out
}

// Preload loads the selected model in the background. Callers must
// only call it when the Local LLM brain is the selected brain
// (auto-load after install/startup); otherwise the model loads on
// first chat so idle RAM stays free. Once per model per process:
// an idle-unloaded model is not reloaded by selector polling.
func (m *Manager) Preload() {
	file := m.UsableSelectedFile()
	if file == "" || m.LoadedFile() == file {
		return
	}
	m.mu.Lock()
	if m.preloadFor == file {
		m.mu.Unlock()
		return
	}
	m.preloadFor = file
	m.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		defer cancel()
		_, _ = m.ensureLoaded(ctx) // failure surfaces on first chat
	}()
}

func copyLimited(dst io.Writer, src io.Reader, limit int64) (int64, error) {
	return io.Copy(dst, io.LimitReader(src, limit+1))
}
