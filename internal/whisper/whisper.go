// Package whisper provides optional, on-device speech-to-text using a
// pinned whisper.cpp engine and model, downloaded only with explicit user
// consent.
//
// The engine (whisper.cpp v1.9.5, build b5454, MIT) and the models
// (ggml-base / ggml-small, MIT) are fetched from fixed HTTPS addresses and
// verified by exact size and SHA-256 before use; verification is
// fail-closed, so a mismatched download is discarded, never installed.
// Status never exposes download addresses or hashes to the UI.
package whisper

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Engine identity, safe to show in the UI.
const (
	EngineVersion = "1.9.5"
	EngineBuild   = "b5454"
	EngineLicense = "MIT"
	ModelLicense  = "MIT"
)

// ErrConsentRequired is returned when a download is requested without the
// user's explicit consent to download the engine/model.
var ErrConsentRequired = errors.New("consent required before downloading the voice engine and model")

// ErrTranscribeBusy: a partial (live interim) transcription was skipped
// because whisper is already busy — partials never queue behind, or block,
// the final transcription.
var ErrTranscribeBusy = errors.New("transcription busy")

const (
	engineZipName = "whisper-bin-x64.zip"
	engineExeName = "whisper-cli.exe"

	// maxWAVBytes caps a single transcription request (1.1 MB).
	maxWAVBytes = 1_100_000

	// Zip-bomb guards for the engine archive.
	maxZipEntryBytes = 64 << 20
	maxZipTotalBytes = 128 << 20
)

// Pinned download locations and digests. These are variables (not consts)
// only so tests in this package can point them at a local test server; in
// production they always hold the pinned values below and the download
// helper refuses anything else.
var (
	engineDownloadURL = "https://github.com/ggml-org/whisper.cpp/releases/download/b5454/whisper-bin-x64.zip"
	engineSize        = int64(8928640)
	engineSHA256      = "6ba69e3482d7826214f90a6a9c84ca07782aec1e1d0c6a7c30c994fd5d816ccb"

	modelDownloadBaseURL = "https://huggingface.co/ggerganov/whisper.cpp/resolve/5359861c739e955e79d9a303bcbc70fb988958b1/"
)

type modelSpec struct {
	id     string
	name   string
	file   string
	size   int64
	sha256 string
}

// modelCatalog is a var only so tests can substitute a tiny model payload.
var modelCatalog = []modelSpec{
	{
		id:     "base",
		name:   "Whisper Base",
		file:   "ggml-base.bin",
		size:   147951465,
		sha256: "60ed5bc3dd14eea856493d334349b405782ddcaf0028d4b5df4088345fba2efe",
	},
	{
		id:     "small",
		name:   "Whisper Small",
		file:   "ggml-small.bin",
		size:   487601967,
		sha256: "1be3a9b2063867b937e64e2ec7483364a79917e157fa98c5d94b5c1fffea987b",
	},
}

func findModel(id string) (modelSpec, bool) {
	for _, m := range modelCatalog {
		if m.id == id {
			return m, true
		}
	}
	return modelSpec{}, false
}

func (s modelSpec) downloadURL() string { return modelDownloadBaseURL + s.file }

// Manager owns the whisper engine/model under <dataDir>/whisper:
//
//	whisper-cli.exe, *.dll        engine
//	models/ggml-<id>.bin          models
//	selected-model.txt            persisted model choice ("base"/"small")
type Manager struct {
	dataDir string

	mu                 sync.Mutex
	dlState            string // idle|downloading|done|failed|cancelled
	dlPercent          int
	dlModel            string
	dlMessage          string
	downloading        bool
	cancel             context.CancelFunc
	transcribeGen      int64
	transcribeCancel   context.CancelFunc
	transcribeCancelID int64      // registration token: stale defers never clear a newer cancel
	transcribeMu       sync.Mutex // one whisper process at a time (CPU)
	partialCancel      context.CancelFunc
	verifiedMu         sync.Mutex
	verified           map[string]verifiedEntry
	verifying          map[string]bool
	bundledMu          sync.Mutex
	bundledDone        bool
	smokeOK            bool
	smokeChecked       bool
	lastDiag           map[string]any
}
type verifiedEntry struct {
	size  int64
	mtime int64
	ok    bool
}

// CancelTranscribe stops an in-flight transcription (Stop latch): the
// generation bump makes any late result invalid.
func (m *Manager) CancelTranscribe() {
	m.mu.Lock()
	m.transcribeGen++
	cancel := m.transcribeCancel
	partial := m.partialCancel
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if partial != nil {
		partial() // SAPI may hold transcribeCancel; partial still dies
	}
}

// New creates a Manager rooted at dataDir. Nothing is downloaded or created
// until StartDownload is called with consent.
func New(dataDir string) *Manager {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = "."
	}
	m := &Manager{dataDir: dataDir, dlState: "idle"}
	m.migrateLegacy()
	if _, err := os.Stat(m.rootDir()); err == nil {
		hideFolder(m.rootDir())
	}
	return m
}

// rootDir is the hidden voice component folder:
// %APPDATA%\OrbitalAgent\voice (hidden attribute on Windows), so the
// downloaded-once model is preserved across updates and not deleted
// by accident from a visible folder.
func (m *Manager) rootDir() string { return filepath.Join(m.dataDir, "voice") }
func (m *Manager) legacyRootDir() string {
	return filepath.Join(m.dataDir, "whisper")
}

// migrateLegacy moves a pre-v4.9 whisper/ component into voice/ once,
// preserving the already-downloaded model (no re-download).
func (m *Manager) migrateLegacy() {
	legacy, root := m.legacyRootDir(), m.rootDir()
	if _, err := os.Stat(legacy); err != nil {
		return
	}
	if _, err := os.Stat(root); os.IsNotExist(err) {
		if err := os.Rename(legacy, root); err == nil {
			hideFolder(root)
			return
		}
	}
	// Both exist: move model/engine files that are missing in voice/.
	_ = os.MkdirAll(m.modelsDir(), 0o755)
	entries, _ := os.ReadDir(legacy)
	for _, e := range entries {
		src := filepath.Join(legacy, e.Name())
		dst := filepath.Join(root, e.Name())
		if e.IsDir() {
			sub, _ := os.ReadDir(src)
			for _, se := range sub {
				s2 := filepath.Join(src, se.Name())
				d2 := filepath.Join(dst, se.Name())
				if _, err := os.Stat(d2); os.IsNotExist(err) {
					_ = os.MkdirAll(dst, 0o755)
					_ = os.Rename(s2, d2)
				}
			}
			continue
		}
		if _, err := os.Stat(dst); os.IsNotExist(err) {
			_ = os.Rename(src, dst)
		}
	}
	hideFolder(root)
}
func (m *Manager) enginePath() string {
	return filepath.Join(m.rootDir(), engineExeName)
}
func (m *Manager) modelsDir() string { return filepath.Join(m.rootDir(), "models") }
func (m *Manager) modelPath(s modelSpec) string {
	return filepath.Join(m.modelsDir(), s.file)
}
func (m *Manager) selectedPath() string {
	return filepath.Join(m.rootDir(), "selected-model.txt")
}

// engineReady: exe AND its DLLs (a lone exe crashes on Windows).
func (m *Manager) engineReady() bool {
	st, err := os.Stat(m.enginePath())
	if err != nil || st.IsDir() || st.Size() == 0 {
		return false
	}
	dlls, _ := filepath.Glob(filepath.Join(m.rootDir(), "*.dll"))
	for _, d := range dlls {
		if fi, err := os.Stat(d); err == nil && fi.Size() > 0 {
			return true
		}
	}
	return false
}

// modelVerified: hash-verified, cached by size+mtime (488MB hash is not
// repeated per status poll). Async when unknown: returns (false,false).
func (m *Manager) modelVerified(s modelSpec) (verified, known bool) {
	st, err := os.Stat(m.modelPath(s))
	if err != nil || st.Size() != s.size {
		return false, true
	}
	m.verifiedMu.Lock()
	if m.verified == nil {
		m.verified = map[string]verifiedEntry{}
	}
	e, ok := m.verified[s.id]
	if ok && e.size == st.Size() && e.mtime == st.ModTime().UnixNano() {
		m.verifiedMu.Unlock()
		return e.ok, true
	}
	if m.verifying == nil {
		m.verifying = map[string]bool{}
	}
	if m.verifying[s.id] {
		m.verifiedMu.Unlock()
		return false, false
	}
	m.verifying[s.id] = true
	m.verifiedMu.Unlock()
	go m.verifyModelAsync(s)
	return false, false
}
func (m *Manager) verifyModelAsync(s modelSpec) {
	before, _ := os.Stat(m.modelPath(s))
	err := verifyFile(m.modelPath(s), s.size, s.sha256)
	after, _ := os.Stat(m.modelPath(s))
	m.verifiedMu.Lock()
	if m.verified == nil {
		m.verified = map[string]verifiedEntry{}
	}
	// Cache only if the file did not change while hashing: pairing a
	// hash of the old bytes with the new file's mtime would trust a
	// replacement that was never verified.
	if before != nil && after != nil && before.Size() == after.Size() &&
		before.ModTime().UnixNano() == after.ModTime().UnixNano() {
		m.verified[s.id] = verifiedEntry{size: s.size,
			mtime: after.ModTime().UnixNano(), ok: err == nil}
	}
	delete(m.verifying, s.id)
	m.verifiedMu.Unlock()
}
func (m *Manager) seedVerified(s modelSpec) {
	st, err := os.Stat(m.modelPath(s))
	if err != nil {
		return
	}
	m.verifiedMu.Lock()
	if m.verified == nil {
		m.verified = map[string]verifiedEntry{}
	}
	m.verified[s.id] = verifiedEntry{size: st.Size(), mtime: st.ModTime().UnixNano(), ok: true}
	m.verifiedMu.Unlock()
}

// Ready: engine+DLLs, a selected-or-fallback model installed+verified.
func (m *Manager) Ready() bool {
	if !m.engineReady() {
		return false
	}
	sel := m.selectedModel()
	if sel == "" {
		return false
	}
	spec, _ := findModel(sel)
	v, known := m.modelVerified(spec)
	return known && v
}

func (m *Manager) modelInstalled(s modelSpec) bool {
	st, err := os.Stat(m.modelPath(s))
	return err == nil && !st.IsDir() && st.Size() == s.size
}

// selectedModel returns the persisted choice, falling back to an installed
// model, or "" when nothing is usable yet.
func (m *Manager) selectedModel() string {
	if data, err := os.ReadFile(m.selectedPath()); err == nil {
		id := strings.TrimSpace(string(data))
		if spec, ok := findModel(id); ok && m.modelInstalled(spec) {
			return id
		}
	}
	// Fallback: any installed model, Small first (Bangla quality).
	for i := len(modelCatalog) - 1; i >= 0; i-- {
		if m.modelInstalled(modelCatalog[i]) {
			return modelCatalog[i].id
		}
	}
	return ""
}

// Status returns UI-safe state: no download addresses, no hashes.
func (m *Manager) Status() map[string]any {
	m.mu.Lock()
	dl := map[string]any{
		"state":   m.dlState,
		"percent": m.dlPercent,
		"model":   m.dlModel,
		"message": m.dlMessage,
	}
	m.mu.Unlock()

	models := make([]map[string]any, 0, len(modelCatalog))
	for _, s := range modelCatalog {
		models = append(models, map[string]any{
			"id":        s.id,
			"name":      s.name,
			"sizeMb":    int(math.Round(float64(s.size) / 1e6)),
			"license":   ModelLicense,
			"installed": m.modelInstalled(s),
		})
	}
	sel := m.selectedModel()
	verified, known := false, true
	if sel != "" {
		spec, _ := findModel(sel)
		verified, known = m.modelVerified(spec)
	}
	m.mu.Lock()
	smoke, smokeChecked := m.smokeOK, m.smokeChecked
	m.mu.Unlock()
	return map[string]any{
		"engineReady":   m.engineReady(),
		"ready":         m.engineReady() && sel != "" && known && verified,
		"selected":      sel,
		"modelVerified": verified,
		"verifying":     sel != "" && !known,
		"repairNeeded":  sel != "" && known && !verified,
		"smokeOk":       smoke,
		"smokeChecked":  smokeChecked,
		"models":        models,
		"download":      dl,
		"engineVersion": EngineVersion,
		"bundled":       Bundled(),
		"lastDiag":      m.LastDiag(),
	}
}

// StartDownload begins an asynchronous download of the engine (if missing)
// followed by the requested model, then persists it as the selected model.
// Progress is reported through Status. Consent is mandatory.
func (m *Manager) StartDownload(model string, consent bool) error {
	spec, ok := findModel(strings.TrimSpace(strings.ToLower(model)))
	if !ok {
		return fmt.Errorf("unknown voice model %q", model)
	}
	if !consent {
		return ErrConsentRequired
	}
	m.mu.Lock()
	if m.downloading {
		m.mu.Unlock()
		return errors.New("a voice model download is already in progress")
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.downloading = true
	m.cancel = cancel
	m.dlState = "downloading"
	m.dlPercent = 0
	m.dlModel = spec.id
	m.dlMessage = "Preparing download..."
	m.mu.Unlock()

	go m.runDownload(ctx, cancel, spec)
	return nil
}

// LastDiag returns last transcription diagnostics (no audio/text content
// beyond result class): model, language, seconds, peak/rms, outcome.
func (m *Manager) LastDiag() map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]any{}
	for k, v := range m.lastDiag {
		out[k] = v
	}
	return out
}

func (m *Manager) setDiag(d map[string]any) {
	m.mu.Lock()
	m.lastDiag = d
	m.mu.Unlock()
}

// StartRepair: one-tap verify+repair. Selected model (or Small) is
// hash-checked and re-downloaded if corrupt/missing; a non-running
// engine is removed so it re-downloads. Progress via Status.
func (m *Manager) StartRepair() error {
	m.mu.Lock()
	downloading := m.downloading
	m.mu.Unlock()
	if downloading {
		// Never delete/reset the engine under an in-flight download;
		// StartDownload would only reject after the damage was done.
		return errors.New("a voice model download is already in progress")
	}
	// Engine repairs from the bundled copy (no download); the AppData
	// model is hash-verified and re-downloaded only if corrupt/missing.
	m.bundledMu.Lock()
	m.bundledDone = false
	m.bundledMu.Unlock()
	_ = m.EnsureBundled()
	sel := m.selectedModel()
	if sel == "" {
		sel = "small"
	}
	if m.engineReady() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		err := m.smokeTest(ctx)
		cancel()
		if err != nil {
			_ = os.Remove(m.enginePath())
			if dlls, _ := filepath.Glob(filepath.Join(m.rootDir(), "*.dll")); dlls != nil {
				for _, d := range dlls {
					_ = os.Remove(d)
				}
			}
		}
	}
	return m.StartDownload(sel, true)
}

// CancelDownload cancels an in-progress download. Any partial file is kept
// so a later download can resume it. No-op when idle.
func (m *Manager) CancelDownload() {
	m.mu.Lock()
	cancel := m.cancel
	if m.downloading {
		m.dlMessage = "Cancelling..."
	}
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (m *Manager) setDownload(state string, percent int, message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if state != "" {
		m.dlState = state
	}
	if percent >= 0 {
		if percent > 100 {
			percent = 100
		}
		m.dlPercent = percent
	}
	if message != "" {
		m.dlMessage = message
	}
}

func (m *Manager) runDownload(ctx context.Context, cancel context.CancelFunc, spec modelSpec) {
	defer cancel()
	err := m.downloadAll(ctx, spec)

	m.mu.Lock()
	m.downloading = false
	m.cancel = nil
	switch {
	case err == nil:
		m.dlState = "done"
		m.dlPercent = 100
		m.dlMessage = "Voice model ready."
	case ctx.Err() != nil:
		m.dlState = "cancelled"
		m.dlMessage = "Download cancelled. Partial download kept for resume."
	default:
		m.dlState = "failed"
		m.dlMessage = err.Error()
	}
	m.mu.Unlock()
}

func (m *Manager) downloadAll(ctx context.Context, spec modelSpec) error {
	if err := os.MkdirAll(m.modelsDir(), 0o755); err != nil {
		return errors.New("could not create the voice model folder")
	}
	hideFolder(m.rootDir())

	_ = m.EnsureBundled()
	needEngine := !m.engineReady()
	needModel := true
	if m.modelInstalled(spec) {
		// Size alone is not proof: verify an existing model before trusting
		// it, and re-download if it does not match the pinned digest.
		m.setDownload("", -1, "Checking installed model...")
		if err := verifyFile(m.modelPath(spec), spec.size, spec.sha256); err == nil {
			needModel = false
		} else {
			_ = os.Remove(m.modelPath(spec))
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	var total int64
	if needEngine {
		total += engineSize
	}
	if needModel {
		total += spec.size
	}
	var doneBase int64
	progress := func(stageDone int64) {
		if total <= 0 {
			m.setDownload("", 100, "")
			return
		}
		pct := int((doneBase + stageDone) * 100 / total)
		m.setDownload("", pct, "")
	}

	if needEngine {
		m.setDownload("", -1, "Downloading voice engine...")
		zipPath := filepath.Join(m.rootDir(), engineZipName)
		if err := downloadFile(ctx, engineDownloadURL, zipPath, engineSize, engineSHA256, progress); err != nil {
			return err
		}
		doneBase += engineSize
		progress(0)
		m.setDownload("", -1, "Installing voice engine...")
		if err := extractEngineZip(zipPath, m.rootDir()); err != nil {
			return err
		}
		_ = os.Remove(zipPath)
		if !m.engineReady() {
			return errors.New("voice engine install did not produce " + engineExeName)
		}
	}

	if needModel {
		m.setDownload("", -1, "Downloading "+spec.name+" model...")
		if err := downloadFile(ctx, spec.downloadURL(), m.modelPath(spec), spec.size, spec.sha256, progress); err != nil {
			return err
		}
		doneBase += spec.size
		progress(0)
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	m.seedVerified(spec) // download path already hash-verified
	if err := m.smokeTest(ctx); err != nil {
		return err
	}
	return m.persistSelected(spec.id)
}

func (m *Manager) persistSelected(id string) error {
	if err := os.MkdirAll(m.rootDir(), 0o755); err != nil {
		return errors.New("could not save the selected voice model")
	}
	tmp := m.selectedPath() + ".tmp"
	if err := os.WriteFile(tmp, []byte(id+"\n"), 0o644); err != nil {
		return errors.New("could not save the selected voice model")
	}
	_ = os.Remove(m.selectedPath()) // Windows rename cannot overwrite.
	if err := os.Rename(tmp, m.selectedPath()); err != nil {
		_ = os.Remove(tmp)
		return errors.New("could not save the selected voice model")
	}
	return nil
}

// --- transcription ---

var transcribeTimeout = 120 * time.Second

// Transcribe runs the local whisper engine over a WAV clip (max 1.1 MB).
// lang is "en", "bn" or "auto" (empty means auto).
// Transcribe is the final full-clip transcription; it waits its turn.
// stoppedSince reports whether CancelTranscribe (Stop latch) fired
// after gen was captured. A queued final, an empty-retry, or a SAPI
// fallback must never run — or return words — after Stop.
func (m *Manager) stoppedSince(gen int64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.transcribeGen != gen
}

func (m *Manager) currentGen() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.transcribeGen
}

// runSAPI runs the SAPI fallback under a context CancelTranscribe can
// kill (previously Stop could not stop the 30s PowerShell recognizer
// and its late result was returned as if Stop never happened).
func (m *Manager) runSAPI(wav []byte, lang string, gen int64) (string, error) {
	ctx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	if m.transcribeGen != gen {
		m.mu.Unlock()
		cancel()
		return "", ErrStopped
	}
	m.transcribeCancelID++
	id := m.transcribeCancelID
	m.transcribeCancel = cancel
	m.mu.Unlock()
	defer func() {
		cancel()
		m.mu.Lock()
		if m.transcribeCancelID == id {
			m.transcribeCancel = nil
		}
		m.mu.Unlock()
	}()
	text, err := sapiTranscribe(ctx, wav, lang)
	if m.stoppedSince(gen) {
		return "", ErrStopped
	}
	return text, err
}

func (m *Manager) Transcribe(wav []byte, lang string) (string, error) {
	gen := m.currentGen()
	// Final cancels any in-flight partial: final never queues behind it.
	m.mu.Lock()
	pc := m.partialCancel
	m.mu.Unlock()
	if pc != nil {
		pc()
	}
	_ = m.EnsureBundled()
	if !m.engineReady() || m.selectedModel() == "" {
		// Whisper unavailable: Windows SAPI offline recognizer is
		// primary, not a dead end.
		if t2, e2 := m.runSAPI(wav, lang, gen); e2 == nil && strings.TrimSpace(t2) != "" {
			m.setDiag(map[string]any{"engine": "sapi-primary", "lang": lang, "result": "ok"})
			return t2, nil
		} else if errors.Is(e2, ErrStopped) {
			return "", ErrStopped
		}
	}
	m.transcribeMu.Lock()
	defer m.transcribeMu.Unlock()
	if m.stoppedSince(gen) {
		// Stop fired while queued behind a partial/final: do not
		// start a fresh transcription the user already stopped.
		return "", ErrStopped
	}
	text, err := m.transcribeLocked(wav, lang, false, false)
	if err == nil && strings.TrimSpace(text) == "" {
		// Empty retry: same clip boosted, Bangla first then English.
		for _, l := range []string{"bn", "en"} {
			if m.stoppedSince(gen) {
				return "", ErrStopped
			}
			t2, e2 := m.transcribeLocked(wav, l, false, true)
			if errors.Is(e2, ErrStopped) {
				return "", ErrStopped
			}
			if e2 == nil && strings.TrimSpace(t2) != "" {
				return t2, nil
			}
		}
		err = ErrEmpty
	}
	if err != nil && (errors.Is(err, ErrEmpty) || errors.Is(err, ErrEngineMissing) ||
		errors.Is(err, ErrModelMissing) || errors.Is(err, ErrModelCorrupt)) {
		if m.stoppedSince(gen) {
			return "", ErrStopped
		}
		// Cloud-free fallback: Windows SAPI recognizer (offline, already
		// on the laptop). English speech failing in whisper must not
		// dead-end at "heard sound, not words".
		if t2, e2 := m.runSAPI(wav, lang, gen); e2 == nil && strings.TrimSpace(t2) != "" {
			m.setDiag(map[string]any{"engine": "sapi-fallback", "lang": lang,
				"result": "ok", "whisperError": err.Error()})
			return t2, nil
		} else if errors.Is(e2, ErrStopped) {
			return "", ErrStopped
		}
	}
	return text, err
}

// TranscribePartial is a live interim chunk (overlapping window while the
// user is still speaking). If whisper is busy it returns ErrTranscribeBusy
// immediately — the next chunk 1.6s later carries the words anyway.
func (m *Manager) TranscribePartial(wav []byte, lang string) (string, error) {
	if !m.transcribeMu.TryLock() {
		return "", ErrTranscribeBusy
	}
	defer m.transcribeMu.Unlock()
	return m.transcribeLocked(wav, lang, true, false)
}

func (m *Manager) transcribeLocked(wav []byte, lang string, partial, boost bool) (string, error) {
	if len(wav) > maxWAVBytes {
		return "", fmt.Errorf("audio clip is too large (max %d bytes)", maxWAVBytes)
	}
	if err := validateWAV(wav); err != nil {
		return "", ErrAudioInvalid
	}
	langCode, err := normalizeLang(lang)
	if err != nil {
		return "", err
	}
	_ = m.EnsureBundled()
	if !m.engineReady() {
		return "", ErrEngineMissing
	}
	selected := m.selectedModel()
	if selected == "" {
		return "", ErrModelMissing
	}
	spec, _ := findModel(selected)
	if !m.modelInstalled(spec) {
		return "", ErrModelMissing
	}
	if v, known := m.modelVerified(spec); known && !v {
		return "", ErrModelCorrupt
	}
	processed, stats, perr := ProcessWAV(wav, boost)
	m.setDiag(map[string]any{"engine": "whisper", "model": selected,
		"lang": langCode, "seconds": stats.DurationSec,
		"peak": stats.Peak, "rms": stats.RMS, "partial": partial})
	if perr != nil {
		return "", perr
	}
	wav = processed

	tmpDir, err := os.MkdirTemp("", "orbital-whisper-*")
	if err != nil {
		return "", errors.New("could not prepare temporary audio file")
	}
	defer os.RemoveAll(tmpDir)
	wavPath := filepath.Join(tmpDir, "audio.wav")
	if err := os.WriteFile(wavPath, wav, 0o600); err != nil {
		return "", errors.New("could not prepare temporary audio file")
	}

	timeout := transcribeTimeout
	if partial {
		timeout = 12 * time.Second // partial short deadline
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	if partial {
		m.mu.Lock()
		m.partialCancel = cancel
		m.mu.Unlock()
		defer func() {
			m.mu.Lock()
			m.partialCancel = nil
			m.mu.Unlock()
		}()
	}
	defer cancel()
	m.mu.Lock()
	gen := m.transcribeGen
	m.transcribeCancelID++
	cancelID := m.transcribeCancelID
	m.transcribeCancel = cancel
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		if m.transcribeCancelID == cancelID {
			m.transcribeCancel = nil
		}
		m.mu.Unlock()
	}()
	args := []string{"-m", m.modelPath(spec), "-f", wavPath, "-l", langCode, "-nt",
		// v7.28.1 voice accuracy (whisper.cpp, MIT): deterministic
		// decoding, vocabulary prompt bias for Orbital/app/Bangla-roman
		// commands, non-speech token suppression, no-speech gate so
		// fan/noise does not become fake words.
		"--temperature", "0", "--suppress-nst", "--no-speech-thold", "0.6",
		"--prompt", "Orbital, open Chrome, YouTube, CapCut, Photoshop, Settings, downloads, scroll koro, kholo, bondho koro, thamo, chaliye jao, অরবিটাল, খোলো, বন্ধ করো, থামো।"}
	if partial {
		// Greedy + 2 threads: partials must not load the laptop.
		args = append(args, "-bs", "1", "-bo", "1", "-t", "2")
	} else {
		args = append(args, "-bs", "5", "-bo", "5", "-t", "4")
	}
	cmd := exec.CommandContext(ctx, m.enginePath(), args...)
	cmd.Dir = m.rootDir()
	hideWindow(cmd)
	var stdout bytes.Buffer
	stderr := &limitedBuffer{limit: 8192}
	cmd.Stdout = &stdout
	cmd.Stderr = stderr
	runErr := cmd.Run()
	m.mu.Lock()
	stopped := m.transcribeGen != gen
	m.mu.Unlock()
	if stopped {
		return "", ErrStopped
	}
	if ctx.Err() == context.DeadlineExceeded {
		return "", ErrTimeout
	}
	if runErr != nil {
		detail := sanitizeDetail(stderr.String(), m.enginePath(), m.modelPath(spec), wavPath)
		if detail != "" {
			return "", fmt.Errorf("transcription failed: %s", detail)
		}
		return "", errors.New("transcription failed")
	}

	// -nt prints one segment per line; join into a single sentence.
	var parts []string
	for _, line := range strings.Split(stdout.String(), "\n") {
		if s := strings.TrimSpace(line); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " "), nil
}

func normalizeLang(lang string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "", "auto":
		return "auto", nil
	case "en", "english":
		return "en", nil
	case "bn", "bangla", "bengali":
		return "bn", nil
	default:
		return "", fmt.Errorf("unsupported language %q (use en, bn or auto)", lang)
	}
}

// validateWAV checks RIFF/WAVE structure: a sane fmt chunk before a
// non-empty data chunk, with all chunk bounds inside the buffer.
func validateWAV(b []byte) error {
	invalid := errors.New("invalid WAV audio")
	if len(b) < 44 {
		return invalid
	}
	if string(b[0:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return invalid
	}
	riffSize := binary.LittleEndian.Uint32(b[4:8])
	if riffSize < 36 || uint64(riffSize)+8 > uint64(len(b)) {
		return errors.New("truncated WAV audio")
	}
	end := int(riffSize) + 8

	seenFmt, seenData := false, false
	for off := 12; off+8 <= end; {
		id := string(b[off : off+4])
		size := binary.LittleEndian.Uint32(b[off+4 : off+8])
		body := off + 8
		if uint64(body)+uint64(size) > uint64(end) {
			return errors.New("truncated WAV audio")
		}
		switch id {
		case "fmt ":
			if size < 16 {
				return invalid
			}
			format := binary.LittleEndian.Uint16(b[body:])
			channels := binary.LittleEndian.Uint16(b[body+2:])
			sampleRate := binary.LittleEndian.Uint32(b[body+4:])
			bits := binary.LittleEndian.Uint16(b[body+14:])
			if format != 1 && format != 3 { // PCM or IEEE float
				return errors.New("unsupported WAV encoding (PCM required)")
			}
			if channels < 1 || channels > 8 || sampleRate < 8000 || sampleRate > 192000 {
				return invalid
			}
			if bits != 8 && bits != 16 && bits != 24 && bits != 32 {
				return invalid
			}
			if format == 3 && bits != 32 {
				// IEEE float is only decoded at 32-bit; float16/24
				// would be misread as PCM integers (garbage audio).
				return errors.New("unsupported WAV encoding (PCM required)")
			}
			seenFmt = true
		case "data":
			if !seenFmt {
				return invalid
			}
			if size == 0 {
				return errors.New("WAV audio contains no samples")
			}
			seenData = true
		}
		// Chunks are word-aligned.
		off = body + int(size) + int(size&1)
	}
	if !seenFmt || !seenData {
		return invalid
	}
	return nil
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (w *limitedBuffer) Write(p []byte) (int, error) {
	if room := w.limit - w.buf.Len(); room > 0 {
		if len(p) > room {
			w.buf.Write(p[:room])
		} else {
			w.buf.Write(p)
		}
	}
	return len(p), nil
}

func (w *limitedBuffer) String() string { return w.buf.String() }

// sanitizeDetail returns the first useful stderr line with local paths
// removed, so errors are safe to show in the UI.
func sanitizeDetail(s string, paths ...string) string {
	for _, p := range paths {
		if p != "" {
			s = strings.ReplaceAll(s, p, filepath.Base(p))
		}
	}
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if len(line) > 300 {
			line = line[:300]
		}
		return line
	}
	return ""
}

// --- pinned download helper ---

// allowedDownloadURL reports whether raw is exactly one of the pinned
// addresses. Plain HTTP is accepted only for a loopback host, which can
// only happen when tests override the pinned variables.
func allowedDownloadURL(raw string) bool {
	allowed := raw == engineDownloadURL
	if !allowed {
		for _, s := range modelCatalog {
			if raw == s.downloadURL() {
				allowed = true
				break
			}
		}
	}
	if !allowed {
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

func downloadClient() *http.Client {
	return &http.Client{
		// No overall timeout: models are large and links may be slow.
		// Cancellation is via context; header wait is bounded.
		Transport: &http.Transport{ResponseHeaderTimeout: 60 * time.Second},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			// The pinned address redirects to a CDN; the exact size+hash
			// check on the payload is what makes that safe. Never follow
			// a downgrade to plain HTTP (loopback test servers aside).
			if req.URL.Scheme == "https" {
				return nil
			}
			if req.URL.Scheme == "http" && isLoopbackHost(req.URL.Hostname()) {
				return nil
			}
			return errors.New("blocked insecure redirect")
		},
	}
}

// downloadFile fetches a pinned file to dest, resuming a ".part" file with
// a Range request when present, and verifying exact size and SHA-256.
// A hash mismatch discards the partial file (fail-closed). Error messages
// never contain the download address.
func downloadFile(ctx context.Context, rawURL, dest string, size int64, sha256Hex string, progress func(done int64)) error {
	if !allowedDownloadURL(rawURL) {
		return errors.New("download blocked: address is not on the pinned allowlist")
	}
	if size <= 0 || len(sha256Hex) != 64 {
		return errors.New("download blocked: missing pinned size or digest")
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return errors.New("could not create the download folder")
	}

	part := dest + ".part"
	if st, err := os.Stat(dest); err == nil && !st.IsDir() {
		if verifyFile(dest, size, sha256Hex) == nil {
			if progress != nil {
				progress(size)
			}
			return nil
		}
		// Reuse a short existing file as the resume base, else discard.
		if st.Size() < size {
			if _, err := os.Stat(part); os.IsNotExist(err) {
				_ = os.Rename(dest, part)
			} else {
				_ = os.Remove(dest)
			}
		} else {
			_ = os.Remove(dest)
		}
	}

	client := downloadClient()
	for attempt := 0; attempt < 3; attempt++ {
		var offset int64
		if st, err := os.Stat(part); err == nil {
			offset = st.Size()
		}
		if offset > size {
			_ = os.Remove(part)
			offset = 0
		}
		if offset == size {
			if verifyFile(part, size, sha256Hex) == nil {
				return installPart(part, dest, size, progress)
			}
			_ = os.Remove(part) // complete but corrupt: start over
			offset = 0
		}

		reqCtx, reqCancel := context.WithCancel(ctx)
		defer reqCancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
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
			if offset == size && verifyFile(part, size, sha256Hex) == nil {
				return installPart(part, dest, size, progress)
			}
			_ = os.Remove(part)
			continue
		default:
			resp.Body.Close()
			return fmt.Errorf("download failed: server returned status %d", resp.StatusCode)
		}

		written, copyErr := writePart(ctx, part, resp.Body, offset, size, progress, reqCancel)
		resp.Body.Close()
		reqCancel()
		if copyErr != nil {
			return copyErr
		}
		if offset+written != size {
			// Short read: keep the partial file for resume.
			return errors.New("download interrupted; partial file kept for resume")
		}
		if err := verifyFile(part, size, sha256Hex); err != nil {
			_ = os.Remove(part)
			return errors.New("download failed SHA-256 verification; file discarded")
		}
		return installPart(part, dest, size, progress)
	}
	return errors.New("download failed: server did not honour resume requests")
}

func validContentRange(header string, offset int64) bool {
	// Expect "bytes <offset>-<end>/<total|*>".
	var start, end int64
	var total string
	if _, err := fmt.Sscanf(header, "bytes %d-%d/%s", &start, &end, &total); err != nil {
		return false
	}
	return start == offset && end >= start
}

// writePart streams body into the .part file starting at offset, refusing
// to write past the pinned size.
var downloadStallTimeout = 30 * time.Second

func writePart(ctx context.Context, part string, body io.Reader, offset, size int64, progress func(done int64), cancelRequest context.CancelFunc) (int64, error) {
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
		return 0, errors.New("could not write the download file")
	}
	defer f.Close()

	if progress != nil {
		progress(offset)
	}
	var written int64
	buf := make([]byte, 64<<10)
	for {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		remaining := size - offset - written
		// Read at most one byte past the pinned size to detect overruns.
		toRead := int64(len(buf))
		if remaining+1 < toRead {
			toRead = remaining + 1
		}
		n, readErr := body.Read(buf[:toRead])
		if n > 0 {
			stall.Reset(downloadStallTimeout)
			if int64(n) > remaining {
				f.Close()
				_ = os.Remove(part)
				return written, errors.New("download failed verification (unexpected size); file discarded")
			}
			if _, err := f.Write(buf[:n]); err != nil {
				return written, errors.New("could not write the download file")
			}
			written += int64(n)
			if progress != nil {
				progress(offset + written)
			}
		}
		if readErr == io.EOF {
			return written, nil
		}
		if readErr != nil {
			if ctx.Err() != nil {
				return written, ctx.Err()
			}
			return written, errors.New("download interrupted; partial file kept for resume")
		}
	}
}

func installPart(part, dest string, size int64, progress func(done int64)) error {
	_ = os.Remove(dest) // Windows rename cannot overwrite.
	if err := os.Rename(part, dest); err != nil {
		return errors.New("could not install the downloaded file")
	}
	_ = os.Chmod(dest, 0o644)
	if progress != nil {
		progress(size)
	}
	return nil
}

func verifyFile(path string, size int64, sha256Hex string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Size() != size {
		return fmt.Errorf("size mismatch: got %d, want %d", st.Size(), size)
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), sha256Hex) {
		return errors.New("sha256 mismatch")
	}
	return nil
}

// --- safe engine unzip ---

var drivePrefix = regexp.MustCompile(`^[a-zA-Z]:`)

// extractEngineZip installs only whisper-cli.exe and *.dll (flattened by
// base name) from the verified engine archive. Any entry that attempts
// path traversal, is absolute, or is a symlink rejects the whole archive.
func extractEngineZip(zipPath, destDir string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return errors.New("voice engine package is not a valid archive")
	}
	defer r.Close()

	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return errors.New("could not create the voice engine folder")
	}
	staging, err := os.MkdirTemp(destDir, ".extract-*")
	if err != nil {
		return errors.New("could not create the voice engine folder")
	}
	defer os.RemoveAll(staging)

	var total int64
	var staged []string
	foundExe := false
	for _, entry := range r.File {
		name := strings.ReplaceAll(entry.Name, "\\", "/")
		if strings.HasSuffix(name, "/") {
			continue // directory entry
		}
		if path.IsAbs(name) || drivePrefix.MatchString(name) {
			return fmt.Errorf("voice engine package contains an unsafe path: %q", entry.Name)
		}
		for _, seg := range strings.Split(name, "/") {
			if seg == ".." {
				return fmt.Errorf("voice engine package contains an unsafe path: %q", entry.Name)
			}
		}
		base := path.Base(path.Clean(name))
		lower := strings.ToLower(base)
		if base != engineExeName && !strings.HasSuffix(lower, ".dll") {
			continue // only the CLI and its DLLs are installed
		}
		if entry.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("voice engine package contains an unsafe link: %q", entry.Name)
		}
		if entry.UncompressedSize64 > maxZipEntryBytes {
			return errors.New("voice engine package entry is unexpectedly large")
		}
		total += int64(entry.UncompressedSize64)
		if total > maxZipTotalBytes {
			return errors.New("voice engine package is unexpectedly large")
		}

		rc, err := entry.Open()
		if err != nil {
			return errors.New("could not read the voice engine package")
		}
		outPath := filepath.Join(staging, base)
		out, err := os.OpenFile(outPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			rc.Close()
			return errors.New("could not install the voice engine")
		}
		_, copyErr := io.Copy(out, io.LimitReader(rc, maxZipEntryBytes+1))
		closeErr := out.Close()
		rc.Close()
		if copyErr != nil || closeErr != nil {
			return errors.New("could not install the voice engine")
		}
		if st, err := os.Stat(outPath); err != nil || st.Size() > maxZipEntryBytes {
			return errors.New("voice engine package entry is unexpectedly large")
		}
		if base == engineExeName {
			foundExe = true
		}
		seen := false
		for _, s := range staged {
			if s == base {
				seen = true
			}
		}
		if !seen {
			staged = append(staged, base)
		}
	}
	if !foundExe {
		return errors.New("voice engine package did not contain " + engineExeName)
	}

	// Install DLLs first and the exe last, so engineReady only becomes
	// true once everything it needs is in place.
	for _, pass := range []bool{false, true} {
		for _, base := range staged {
			if (base == engineExeName) != pass {
				continue
			}
			dest := filepath.Join(destDir, base)
			_ = os.Remove(dest)
			if err := os.Rename(filepath.Join(staging, base), dest); err != nil {
				return errors.New("could not install the voice engine")
			}
			if base == engineExeName {
				_ = os.Chmod(dest, 0o755)
			}
		}
	}
	return nil
}

// smokeTest: post-install engine actually runs (Windows only; the exe
// cannot run on the Linux dev box). Failure = not ready, honest error.
func (m *Manager) smokeTest(ctx context.Context) error {
	if runtime.GOOS != "windows" {
		m.mu.Lock()
		m.smokeOK, m.smokeChecked = true, false
		m.mu.Unlock()
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, m.enginePath(), "--help")
	cmd.Dir = m.rootDir()
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	m.mu.Lock()
	m.smokeChecked = true
	m.smokeOK = err == nil || len(out) > 0
	ok := m.smokeOK
	m.mu.Unlock()
	if !ok {
		return errors.New("voice engine installed but does not run; re-download in Settings (antivirus may have blocked it)")
	}
	return nil
}
