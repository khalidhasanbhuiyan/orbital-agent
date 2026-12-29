// Package llm is Orbital's Local LLM brain (v7.6): standard GGUF
// models run inside Orbital via an embedded llama.cpp engine
// (sidecar managed by Orbital, no Ollama, no API key, offline).
// Models live in %LocalAppData%\Orbital\models and the engine
// beside them in %LocalAppData%\Orbital\engine — outside the
// install dir, so a model downloaded once survives update,
// uninstall and reinstall and is auto-detected/auto-selected on
// the next start (see persist.go and README.md). The engine is
// extracted from the exe on first use, like the voice engine.
package llm

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"orbital-agent/internal/config"
)

const (
	engineBuild    = "b13360" // llama.cpp pinned build
	engineZipSize  = 20191945
	engineZipSHA   = "4afd7f75003bbbd8618e435f64e2127d7f0e0be33eabad45be0a3269c0418280"
	gpuEngineURL   = "https://github.com/ggml-org/llama.cpp/releases/download/b13360/llama-b13360-bin-win-vulkan-x64.zip"
	gpuEngineSize  = 30596957
	gpuEngineSHA   = "0c9be39224df80994316990d20d42249eea369fd5d106ed3241ba9f70232d80e"
	idleUnload     = 5 * time.Minute
	maxModelBytes  = 64 << 30
	downloadSuffix = ".part"
)

type CatalogEntry struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Params   string  `json:"params"`
	Quant    string  `json:"quant"`
	Size     int64   `json:"sizeBytes"`
	License  string  `json:"license"`
	MinRAMGB float64 `json:"minRamGb"`
	File     string  `json:"-"`
	URL      string  `json:"-"`
	SHA256   string  `json:"-"`
}

// Catalog: single-file Q4_K_M GGUFs, sizes/hashes verified against
// Hugging Face LFS metadata 2026-12-25. Less-restricted open models
// first; license shown in UI before download.
var Catalog = []CatalogEntry{
	{ID: "qwen2.5-0.5b", Name: "Qwen2.5 0.5B Instruct", Params: "0.5B", Quant: "Q4_K_M", Size: 491400032, License: "Apache-2.0", MinRAMGB: 2,
		File: "qwen2.5-0.5b-instruct-q4_k_m.gguf", URL: "https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF/resolve/main/qwen2.5-0.5b-instruct-q4_k_m.gguf",
		SHA256: "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db"},
	{ID: "qwen2.5-1.5b", Name: "Qwen2.5 1.5B Instruct", Params: "1.5B", Quant: "Q4_K_M", Size: 1117320736, License: "Apache-2.0", MinRAMGB: 4,
		File: "qwen2.5-1.5b-instruct-q4_k_m.gguf", URL: "https://huggingface.co/Qwen/Qwen2.5-1.5B-Instruct-GGUF/resolve/main/qwen2.5-1.5b-instruct-q4_k_m.gguf",
		SHA256: "6a1a2eb6d15622bf3c96857206351ba97e1af16c30d7a74ee38970e434e9407e"},
	{ID: "qwen2.5-3b", Name: "Qwen2.5 3B Instruct", Params: "3B", Quant: "Q4_K_M", Size: 2104932768, License: "Qwen License", MinRAMGB: 6,
		File: "qwen2.5-3b-instruct-q4_k_m.gguf", URL: "https://huggingface.co/Qwen/Qwen2.5-3B-Instruct-GGUF/resolve/main/qwen2.5-3b-instruct-q4_k_m.gguf",
		SHA256: "626b4a6678b86442240e33df819e00132d3ba7dddfe1cdc4fbb18e0a9615c62d"},
	{ID: "gemma3-4b", Name: "Gemma 3 4B Instruct", Params: "4B", Quant: "Q4_K_M", Size: 2489757856, License: "Gemma Terms", MinRAMGB: 8,
		File: "gemma-3-4b-it-Q4_K_M.gguf", URL: "https://huggingface.co/ggml-org/gemma-3-4b-it-GGUF/resolve/main/gemma-3-4b-it-Q4_K_M.gguf",
		SHA256: "882e8d2db44dc554fb0ea5077cb7e4bc49e7342a1f0da57901c0802ea21a0863"},
	{ID: "qwen2.5-7b", Name: "Qwen2.5 7B Instruct", Params: "7B", Quant: "Q4_K_M", Size: 4683074240, License: "Apache-2.0", MinRAMGB: 10,
		File: "Qwen2.5-7B-Instruct-Q4_K_M.gguf", URL: "https://huggingface.co/bartowski/Qwen2.5-7B-Instruct-GGUF/resolve/main/Qwen2.5-7B-Instruct-Q4_K_M.gguf",
		SHA256: "65b8fcd92af6b4fefa935c625d1ac27ea29dcb6ee14589c55a8f115ceaaa1423"},
	{ID: "llama3.1-8b", Name: "Llama 3.1 8B Instruct", Params: "8B", Quant: "Q4_K_M", Size: 4920739232, License: "Llama 3.1 Community", MinRAMGB: 10,
		File: "Meta-Llama-3.1-8B-Instruct-Q4_K_M.gguf", URL: "https://huggingface.co/bartowski/Meta-Llama-3.1-8B-Instruct-GGUF/resolve/main/Meta-Llama-3.1-8B-Instruct-Q4_K_M.gguf",
		SHA256: "7b064f5842bf9532c91456deda288a1b672397a54fa729aa665952863033557c"},
	{ID: "qwen2.5-14b", Name: "Qwen2.5 14B Instruct", Params: "14B", Quant: "Q4_K_M", Size: 8988110976, License: "Apache-2.0", MinRAMGB: 16,
		File: "Qwen2.5-14B-Instruct-Q4_K_M.gguf", URL: "https://huggingface.co/bartowski/Qwen2.5-14B-Instruct-GGUF/resolve/main/Qwen2.5-14B-Instruct-Q4_K_M.gguf",
		SHA256: "e47ad95dad6ff848b431053b375adb5d39321290ea2c638682577dafca87c008"},
}

func catalogByID(id string) (CatalogEntry, bool) {
	for _, e := range Catalog {
		if e.ID == id {
			return e, true
		}
	}
	return CatalogEntry{}, false
}

// fitFor: good / tight / too-big for this machine's RAM. Model file
// + KV cache + app must leave headroom; never recommend too-big.
func fitFor(e CatalogEntry, totalRAMGB float64) string {
	if totalRAMGB <= 0 {
		return "tight"
	}
	need := float64(e.Size)/(1<<30) + 1.5 // KV + runtime + Orbital
	switch {
	case need <= totalRAMGB*0.55:
		return "good"
	case need <= totalRAMGB*0.8:
		return "tight"
	default:
		return "too-big"
	}
}

func recommendedID(totalRAMGB float64) string {
	best := ""
	for _, e := range Catalog {
		if fitFor(e, totalRAMGB) == "good" {
			best = e.ID // largest good fit wins (catalog ascending)
		}
	}
	if best == "" {
		best = Catalog[0].ID
	}
	return best
}

type InstalledModel struct {
	File     string `json:"file"`
	Name     string `json:"name"`
	Size     int64  `json:"sizeBytes"`
	Quant    string `json:"quant,omitempty"`
	Params   string `json:"params,omitempty"`
	Vision   bool   `json:"vision"`
	Selected bool   `json:"selected"`
	Loaded   bool   `json:"loaded"`
	Valid    bool   `json:"valid"` // parseable GGUF (+ catalog size); corrupt files list as invalid, never ready
}

type DownloadState struct {
	ID         string `json:"id"`
	Percent    int    `json:"percent"`
	BytesDone  int64  `json:"bytesDone"`
	BytesTotal int64  `json:"bytesTotal"`
	State      string `json:"state"` // downloading|verifying|done|error|cancelled
	Error      string `json:"error,omitempty"`
}

type Manager struct {
	store      *config.Store
	totalRAMGB float64
	root       string // %LocalAppData%\Orbital (override in tests)
	client     *http.Client

	legacyDirs []string // test override; nil = legacyModelDirs()

	discoverMu   sync.Mutex
	loadMu       sync.Mutex // single-flight engine start
	mu           sync.Mutex
	download     *DownloadState
	downloadCtx  context.CancelFunc
	engine       *engineProc
	lastUsed     time.Time
	genCancel    context.CancelFunc
	metaCache    map[string]ggufMeta
	validCache   map[string]validEntry
	migrating    string // legacy model being copied into canonical dir
	migrateTried map[string]bool
	preloadFor   string // model already preloaded this process
}

func NewManager(store *config.Store, totalRAMGB float64) *Manager {
	return &Manager{store: store, totalRAMGB: totalRAMGB,
		client: &http.Client{}, metaCache: map[string]ggufMeta{}}
}

// RootDir: %LocalAppData%\Orbital on Windows (plan), ~/.local/share
// elsewhere. Models survive app update + uninstall-keep-data.
func (m *Manager) RootDir() string {
	if m.root != "" {
		return m.root
	}
	if runtime.GOOS == "windows" {
		if lad := os.Getenv("LOCALAPPDATA"); lad != "" {
			return filepath.Join(lad, "Orbital")
		}
	}
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
		return filepath.Join(xdg, "Orbital")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "Orbital")
}
func (m *Manager) ModelsDir() string { return filepath.Join(m.RootDir(), "models") }
func (m *Manager) engineDir() string { return filepath.Join(m.RootDir(), "engine") }

func (m *Manager) ensureDirs() error {
	if err := os.MkdirAll(m.ModelsDir(), 0o755); err != nil {
		return err
	}
	hideFolder(m.RootDir())
	return nil
}

func (m *Manager) SelectedFile() string {
	if m.store == nil {
		return ""
	}
	v := strings.TrimSpace(m.store.Get().LLMModelFile)
	if v == "" {
		return ""
	}
	return filepath.Base(v)
}

// setSelected persists the selection in config (llmModelFile in
// %APPDATA%\OrbitalAgent\config.json, which also survives
// uninstall/reinstall). Save failures are returned, not swallowed:
// a selection that did not persist must not read as saved.
func (m *Manager) setSelected(file string) error {
	m.mu.Lock()
	if m.preloadFor != file {
		m.preloadFor = "" // new selection may preload (llm brain only)
	}
	m.mu.Unlock()
	if m.store == nil {
		return nil
	}
	_, err := m.store.Update(func(c *config.Config) { c.LLMModelFile = file })
	return err
}

// Installed lists .gguf models (mmproj projectors marked vision,
// not selectable as chat model alone).
func (m *Manager) Installed() []InstalledModel {
	_ = m.ensureDirs()
	entries, _ := os.ReadDir(m.ModelsDir())
	sel := m.SelectedFile()
	loaded := m.LoadedFile()
	out := []InstalledModel{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(name), ".gguf") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		im := InstalledModel{File: name, Name: prettyName(name), Size: info.Size(),
			Selected: name == sel, Loaded: name == loaded,
			Valid: m.validModelFile(filepath.Join(m.ModelsDir(), name), name)}
		if meta, ok := m.meta(name); ok {
			if meta.Name != "" {
				im.Name = meta.Name
			}
			im.Quant, im.Params, im.Vision = meta.Quant, meta.Params, meta.Vision
		}
		if strings.HasPrefix(strings.ToLower(name), "mmproj") {
			im.Vision = true
		}
		out = append(out, im)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (m *Manager) meta(file string) (ggufMeta, bool) {
	// Key by size+mtime: a replaced/repaired file must not keep
	// serving the old file's metadata.
	key := file
	if fi, err := os.Stat(filepath.Join(m.ModelsDir(), file)); err == nil {
		key = fmt.Sprintf("%s|%d|%d", file, fi.Size(), fi.ModTime().UnixNano())
	}
	m.mu.Lock()
	if v, ok := m.metaCache[key]; ok {
		m.mu.Unlock()
		return v, true
	}
	m.mu.Unlock()
	meta, err := parseGGUF(filepath.Join(m.ModelsDir(), file))
	if err != nil {
		return ggufMeta{}, false
	}
	m.mu.Lock()
	if m.metaCache == nil {
		m.metaCache = map[string]ggufMeta{}
	}
	m.metaCache[key] = meta
	m.mu.Unlock()
	return meta, true
}

func prettyName(file string) string {
	s := strings.TrimSuffix(file, filepath.Ext(file))
	s = strings.ReplaceAll(s, "-", " ")
	s = strings.ReplaceAll(s, "_", " ")
	return strings.TrimSpace(s)
}

// Status is the UI-safe manager state (no paths, no URLs, no hashes).
// It runs discovery first, so after a reinstall the already-on-disk
// model shows installed+selected with no download.
func (m *Manager) Status() map[string]any {
	m.EnsureDiscovered()
	installed := m.Installed()
	rec := recommendedID(m.totalRAMGB)
	usable := m.UsableSelectedFile()
	instFiles := map[string]bool{}
	for _, im := range installed {
		if im.Valid && !im.Vision {
			instFiles[im.File] = true // corrupt file != installed
		}
	}
	cat := make([]map[string]any, 0, len(Catalog))
	for _, e := range Catalog {
		cat = append(cat, map[string]any{
			"id": e.ID, "name": e.Name, "params": e.Params, "quant": e.Quant,
			"sizeBytes": e.Size, "license": e.License, "minRamGb": e.MinRAMGB,
			"fit": fitFor(e, m.totalRAMGB), "recommended": e.ID == rec,
			"installed": instFiles[e.File], "selected": e.File == usable,
		})
	}
	m.mu.Lock()
	var dl any
	if m.download != nil {
		cp := *m.download
		dl = &cp
	}
	loaded := ""
	if m.engine != nil {
		loaded = m.engine.modelFile
	}
	m.mu.Unlock()
	return map[string]any{
		"engineReady": m.engineReady(), "engineBuild": engineBuild,
		"loadedModel": loaded, "selectedModel": m.SelectedFile(),
		"usableModel": usable, "modelReady": usable != "",
		"restoringModel":   m.RestoringFile(),
		"partialDownloads": m.PartialDownloads(),
		"totalRamGb":       m.totalRAMGB, "gpuAvailable": gpuAvailable(),
		"gpuEngineInstalled": m.gpuEngineInstalled(), "gpuEngineSizeBytes": gpuEngineSize,
		"downloading": dl, "catalog": cat, "installed": installed,
	}
}

// Download starts a catalog download. Consent is mandatory and the
// size was shown in UI before the click; never auto-download GBs.
// A model already on this PC (canonical dir, or being restored
// from a legacy dir) is selected with NO download and no consent
// prompt — downloaded once means downloaded once. A corrupt or
// truncated file under the catalog name is not adopted; it is
// replaced only after a verified re-download.
func (m *Manager) Download(id string, consent bool) error {
	e, ok := catalogByID(id)
	if !ok {
		return errors.New("unknown model / অজানা মডেল")
	}
	m.EnsureDiscovered()
	if m.validModelFile(filepath.Join(m.ModelsDir(), e.File), e.File) {
		return m.setSelected(e.File)
	}
	if m.RestoringFile() == e.File {
		return nil // copy from this PC in progress; status shows it
	}
	if !consent {
		return errors.New("download needs your confirmation / ডাউনলোডে আপনার অনুমতি লাগবে")
	}
	m.mu.Lock()
	if m.download != nil && (m.download.State == "downloading" || m.download.State == "verifying") {
		m.mu.Unlock()
		return errors.New("a download is already running / একটি ডাউনলোড চলছে")
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.downloadCtx = cancel
	m.download = &DownloadState{ID: id, BytesTotal: e.Size, State: "downloading"}
	m.mu.Unlock()
	go m.runDownload(ctx, e)
	return nil
}

func (m *Manager) CancelDownload() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.downloadCtx != nil {
		m.downloadCtx()
	}
}

func (m *Manager) setDownload(fn func(*DownloadState)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.download != nil {
		fn(m.download)
	}
}

func (m *Manager) runDownload(ctx context.Context, e CatalogEntry) {
	fail := func(err error) {
		state := "error"
		if errors.Is(err, context.Canceled) {
			state = "cancelled"
		}
		m.setDownload(func(d *DownloadState) { d.State = state; d.Error = err.Error() })
	}
	if err := m.ensureDirs(); err != nil {
		fail(err)
		return
	}
	dest := filepath.Join(m.ModelsDir(), e.File)
	part := dest + downloadSuffix
	// Resume a partial download, never restart it: a .part from an
	// interrupted download (or restored from a legacy dir) continues
	// with a Range request. A complete .part (crash before rename)
	// is verified and installed with no network at all. Only a
	// .part that cannot be this model (oversized, or no GGUF magic)
	// is discarded.
	var have int64
	if fi, err := os.Stat(part); err == nil {
		have = fi.Size()
	}
	if have > e.Size || (have >= 4 && !hasGGUFMagic(part)) {
		_ = os.Remove(part)
		have = 0
	}
	if have == e.Size {
		m.finishDownload(part, dest, e, fail)
		return
	}
	if have > 0 {
		m.setDownload(func(s *DownloadState) {
			s.BytesDone = have
			if s.BytesTotal > 0 {
				s.Percent = int(have * 100 / s.BytesTotal)
			}
		})
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.URL, nil)
	if err != nil {
		fail(err)
		return
	}
	if have > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	resp, err := m.client.Do(req)
	if err != nil {
		fail(err)
		return
	}
	defer resp.Body.Close()
	if have > 0 && resp.StatusCode == http.StatusOK {
		have = 0 // server ignored Range: restart cleanly
	}
	if have > 0 && resp.StatusCode == http.StatusPartialContent &&
		!contentRangeStartsAt(resp.Header.Get("Content-Range"), have) {
		fail(errors.New("download resume was refused by the server; tap Download to retry"))
		return
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		fail(fmt.Errorf("download failed (%d)", resp.StatusCode))
		return
	}
	flag := os.O_CREATE | os.O_WRONLY
	if have > 0 {
		flag |= os.O_APPEND
	} else {
		flag |= os.O_TRUNC
	}
	f, err := os.OpenFile(part, flag, 0o644)
	if err != nil {
		fail(err)
		return
	}
	done := have
	buf := make([]byte, 256<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				f.Close()
				fail(werr)
				return
			}
			done += int64(n)
			if done > e.Size {
				f.Close()
				fail(errors.New("download larger than expected; stopped"))
				return
			}
			d := done
			m.setDownload(func(s *DownloadState) {
				s.BytesDone = d
				if s.BytesTotal > 0 {
					s.Percent = int(d * 100 / s.BytesTotal)
				}
			})
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			f.Close()
			fail(rerr)
			return
		}
		if ctx.Err() != nil {
			f.Close()
			fail(ctx.Err())
			return
		}
	}
	if err := f.Close(); err != nil {
		fail(err)
		return
	}
	if done != e.Size {
		// .part stays on disk: next Download resumes from here.
		fail(fmt.Errorf("download incomplete (%d of %d bytes); tap Download to resume", done, e.Size))
		return
	}
	m.finishDownload(part, dest, e, fail)
}

// finishDownload verifies a complete .part (size, SHA-256, GGUF
// header) and installs it as the model, then selects it.
func (m *Manager) finishDownload(part, dest string, e CatalogEntry, fail func(error)) {
	m.setDownload(func(s *DownloadState) {
		s.State = "verifying"
		s.Percent = 100
		s.BytesDone = e.Size
	})
	sum, err := hashFile(part)
	if err != nil {
		fail(err)
		return
	}
	if !strings.EqualFold(sum, e.SHA256) {
		_ = os.Remove(part)
		fail(errors.New("model file failed verification; deleted, please retry"))
		return
	}
	if _, err := parseGGUF(part); err != nil {
		_ = os.Remove(part)
		fail(errors.New("downloaded file is not a valid GGUF model"))
		return
	}
	_ = os.Remove(dest)
	if err := os.Rename(part, dest); err != nil {
		fail(err)
		return
	}
	if err := m.setSelected(e.File); err != nil {
		fail(err)
		return
	}
	m.setDownload(func(s *DownloadState) { s.State = "done"; s.Error = "" })
}

func hasGGUFMagic(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var magic [4]byte
	_, err = io.ReadFull(f, magic[:])
	return err == nil && string(magic[:]) == "GGUF"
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

// AddOwn copies a user-supplied .gguf into the models folder after
// GGUF header validation. Original file is left untouched.
func (m *Manager) AddOwn(path string) (string, error) {
	path = strings.Trim(strings.TrimSpace(path), "\"'")
	if path == "" || !strings.HasSuffix(strings.ToLower(path), ".gguf") {
		return "", errors.New("choose a .gguf model file / .gguf মডেল ফাইল বেছে নিন")
	}
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return "", errors.New("that file was not found / ফাইলটা পাওয়া যায়নি")
	}
	if fi.Size() > maxModelBytes || fi.Size() < 1<<20 {
		return "", errors.New("model file size looks wrong / মডেল ফাইলের সাইজ ঠিক মনে হচ্ছে না")
	}
	if _, err := parseGGUF(path); err != nil {
		return "", errors.New("that is not a valid GGUF model / এটা বৈধ GGUF মডেল নয়")
	}
	if err := m.ensureDirs(); err != nil {
		return "", err
	}
	base := filepath.Base(path)
	dest := filepath.Join(m.ModelsDir(), base)
	if samePath(path, dest) {
		return base, m.setSelected(base)
	}
	src, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer src.Close()
	tmp := dest + ".copying" // not .part: never clobber a resumable download
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(out, io.LimitReader(src, maxModelBytes)); err != nil {
		out.Close()
		_ = os.Remove(tmp)
		return "", err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	_ = os.Remove(dest)
	if err := os.Rename(tmp, dest); err != nil {
		return "", err
	}
	return base, m.setSelected(base)
}

func samePath(a, b string) bool {
	aa, err1 := filepath.Abs(a)
	bb, err2 := filepath.Abs(b)
	return err1 == nil && err2 == nil && strings.EqualFold(aa, bb)
}

// Select picks an installed model (does not load it yet; loading is
// on first chat so idle RAM stays free).
func (m *Manager) Select(file string) error {
	file = filepath.Base(strings.TrimSpace(file))
	if file == "" || !strings.HasSuffix(strings.ToLower(file), ".gguf") ||
		strings.HasPrefix(strings.ToLower(file), "mmproj") {
		return errors.New("choose an installed model / ইনস্টল করা মডেল বেছে নিন")
	}
	if _, err := os.Stat(filepath.Join(m.ModelsDir(), file)); err != nil {
		return errors.New("model not installed / মডেল ইনস্টল করা নেই")
	}
	if !m.validModelFile(filepath.Join(m.ModelsDir(), file), file) {
		return errors.New("that model file is damaged or incomplete; download it again / মডেল ফাইলটা নষ্ট বা অসম্পূর্ণ; আবার ডাউনলোড করুন")
	}
	if m.LoadedFile() != "" && m.LoadedFile() != file {
		m.Unload()
	}
	return m.setSelected(file)
}

// Delete removes a model file and frees the space. A loaded model
// is unloaded first; selection clears if it pointed at the file.
func (m *Manager) Delete(file string) error {
	file = filepath.Base(strings.TrimSpace(file))
	if file == "" || !strings.HasSuffix(strings.ToLower(file), ".gguf") {
		return errors.New("unknown model / অজানা মডেল")
	}
	if m.RestoringFile() == file {
		return errors.New("that model is being restored from this PC; wait a moment / মডেলটা এই পিসি থেকে ফিরিয়ে আনা হচ্ছে; একটু অপেক্ষা করুন")
	}
	if m.LoadedFile() == file {
		m.Unload()
	}
	if err := os.Remove(filepath.Join(m.ModelsDir(), file)); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(m.ModelsDir(), file+downloadSuffix))
	_ = os.Remove(filepath.Join(m.ModelsDir(), file+".migrating"))
	_ = os.Remove(filepath.Join(m.ModelsDir(), file+".copying"))
	m.mu.Lock()
	delete(m.validCache, filepath.Join(m.ModelsDir(), file))
	for k := range m.metaCache {
		if strings.HasPrefix(k, file+"|") {
			delete(m.metaCache, k)
		}
	}
	m.mu.Unlock()
	if m.SelectedFile() == file {
		return m.setSelected("")
	}
	return nil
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

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand unavailable")
	}
	return hex.EncodeToString(b)
}

// extractZipSafe extracts only flat files (engine zips are flat),
// rejecting path traversal and oversized entries.
func extractZipSafe(zipPath, destDir string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer r.Close()
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}
	var total uint64
	seen := map[string]bool{}
	for _, f := range r.File {
		name := filepath.Base(f.Name)
		if name == "." || name == "/" || f.FileInfo().IsDir() {
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return errors.New("engine package contains a symlink")
		}
		if seen[strings.ToLower(name)] {
			return errors.New("engine package contains duplicate files")
		}
		seen[strings.ToLower(name)] = true
		if f.UncompressedSize64 > 512<<20 {
			return errors.New("engine file too large")
		}
		total += f.UncompressedSize64
		if total > 1<<30 {
			return errors.New("engine package too large")
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(filepath.Join(destDir, name),
			os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			rc.Close()
			return err
		}
		_, cerr := io.Copy(out, io.LimitReader(rc, 512<<20))
		rc.Close()
		if err := out.Close(); err != nil {
			return err
		}
		if cerr != nil {
			return cerr
		}
	}
	return nil
}

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
