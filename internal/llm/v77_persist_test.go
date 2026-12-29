package llm

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"orbital-agent/internal/config"
)

// v7.7 persistence: downloaded once -> survives reinstall, is
// auto-detected/auto-selected, never re-downloaded; corrupt files
// are never adopted; .part downloads resume.

func waitDownload(t *testing.T, m *Manager) {
	t.Helper()
	for i := 0; i < 300; i++ {
		st := m.Status()["downloading"].(*DownloadState)
		if st.State == "done" {
			return
		}
		if st.State == "error" || st.State == "cancelled" {
			t.Fatalf("download %s: %s", st.State, st.Error)
		}
		sleepMS(10)
	}
	t.Fatal("download timeout")
}

// tinyCatalog swaps in one small catalog entry served by srv.
func tinyCatalog(t *testing.T, srvURL string, data []byte, sum string) {
	t.Helper()
	orig := Catalog
	t.Cleanup(func() { Catalog = orig })
	Catalog = []CatalogEntry{{ID: "tiny", Name: "Tiny", Size: int64(len(data)),
		File: "tiny.gguf", URL: srvURL + "/tiny.gguf", SHA256: sum}}
}

func tinyData(t *testing.T) ([]byte, string) {
	t.Helper()
	src := filepath.Join(t.TempDir(), "tiny.gguf")
	writeGGUF(t, src, "Tiny")
	data, _ := os.ReadFile(src)
	sum, _ := hashFile(src)
	return data, sum
}

func TestV77ExistingModelDetectedNoDownload(t *testing.T) {
	m := testManager(t, 16)
	data, sum := tinyData(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.ServeContent(w, r, "tiny.gguf", dataTime(), strings.NewReader(string(data)))
	}))
	defer srv.Close()
	tinyCatalog(t, srv.URL, data, sum)
	// Model already on disk (previous install), config knows nothing.
	if err := os.MkdirAll(m.ModelsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.ModelsDir(), "tiny.gguf"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	m.EnsureDiscovered()
	if m.SelectedFile() != "tiny.gguf" || m.UsableSelectedFile() != "tiny.gguf" {
		t.Fatalf("auto-select failed: sel=%q usable=%q", m.SelectedFile(), m.UsableSelectedFile())
	}
	if m.LoadedFile() != "" {
		t.Fatal("discovery must not load weights (idle RAM)")
	}
	// Download click on an installed model: no consent, no network.
	if err := m.Download("tiny", false); err != nil {
		t.Fatalf("existing model download: %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("server hit %d times; model must not re-download", hits.Load())
	}
	st := m.Status()
	if st["modelReady"] != true || st["usableModel"] != "tiny.gguf" {
		t.Fatalf("status not ready: %v %v", st["modelReady"], st["usableModel"])
	}
}

func TestV77SelectedPersistsAcrossRestart(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	root := t.TempDir()
	m := NewManager(config.NewStoreAt(cfgDir), 16)
	m.root = root
	m.legacyDirs = []string{}
	writeGGUF(t, filepath.Join(m.ModelsDir(), "mine.gguf"), "Mine")
	if err := m.Select("mine.gguf"); err != nil {
		t.Fatal(err)
	}
	// Simulated reinstall/restart: new store (reads config.json
	// from disk) + new manager over the same data root.
	m2 := NewManager(config.NewStoreAt(cfgDir), 16)
	m2.root = root
	m2.legacyDirs = []string{}
	if got := m2.store.Get().LLMModelFile; got != "mine.gguf" {
		t.Fatalf("config llmModelFile=%q, want mine.gguf", got)
	}
	m2.EnsureDiscovered()
	if m2.UsableSelectedFile() != "mine.gguf" || !m2.HasUsableModel() {
		t.Fatalf("selected not usable after restart: %q", m2.UsableSelectedFile())
	}
	// Fresh config (settings wiped) still auto-selects the model.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m3 := NewManager(config.NewStoreAt(t.TempDir()), 16)
	m3.root = root
	m3.legacyDirs = []string{}
	m3.EnsureDiscovered()
	if m3.UsableSelectedFile() != "mine.gguf" {
		t.Fatalf("fresh-config auto-select failed: %q", m3.UsableSelectedFile())
	}
	if got := m3.store.Get().LLMModelFile; got != "mine.gguf" {
		t.Fatalf("auto-selection not persisted: %q", got)
	}
}

func TestV77LegacyMigrationCopyNotMove(t *testing.T) {
	m := testManager(t, 16)
	legacy := t.TempDir() // e.g. %APPDATA%\Orbital\models
	m.legacyDirs = []string{legacy}
	writeGGUF(t, filepath.Join(legacy, "old.gguf"), "Old")
	m.discoverSync()
	if m.UsableSelectedFile() != "old.gguf" {
		t.Fatalf("migrated model not selected: %q", m.SelectedFile())
	}
	if _, err := os.Stat(filepath.Join(m.ModelsDir(), "old.gguf")); err != nil {
		t.Fatalf("canonical copy missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(legacy, "old.gguf")); err != nil {
		t.Fatal("legacy source must be left untouched (copy, not move)")
	}
	if got := m.store.Get().LLMModelFile; got != "old.gguf" {
		t.Fatalf("migration selection not persisted: %q", got)
	}
}

func TestV77CorruptModelNotAdopted(t *testing.T) {
	m := testManager(t, 16)
	legacy := t.TempDir()
	m.legacyDirs = []string{legacy}
	// Corrupt legacy + corrupt canonical + mmproj: none adopted.
	_ = os.MkdirAll(m.ModelsDir(), 0o755)
	_ = os.WriteFile(filepath.Join(legacy, "bad.gguf"), make([]byte, 2<<20), 0o644)
	_ = os.WriteFile(filepath.Join(m.ModelsDir(), "bad2.gguf"), []byte("GGUF truncated"), 0o644)
	writeGGUF(t, filepath.Join(m.ModelsDir(), "mmproj-f16.gguf"), "Proj")
	m.discoverSync()
	if m.SelectedFile() != "" || m.HasUsableModel() {
		t.Fatalf("corrupt/mmproj adopted: sel=%q", m.SelectedFile())
	}
	if _, err := os.Stat(filepath.Join(m.ModelsDir(), "bad.gguf")); !os.IsNotExist(err) {
		t.Fatal("corrupt legacy file must not be copied in")
	}
	// Corrupt files stay listed (valid:false) so the user can delete.
	found := false
	for _, im := range m.Installed() {
		if im.File == "bad2.gguf" {
			found = true
			if im.Valid {
				t.Fatal("corrupt file listed as valid")
			}
		}
	}
	if !found {
		t.Fatal("corrupt file should still list for deletion")
	}
	if err := m.Select("bad2.gguf"); err == nil {
		t.Fatal("selecting corrupt model must fail")
	}
	// Selected-but-corrupt config must not read as ready.
	_ = m.setSelected("bad2.gguf")
	if m.UsableSelectedFile() != "" || m.Status()["modelReady"] != false {
		t.Fatal("corrupt selection reads as ready")
	}
}

func TestV77CorruptCatalogFileReplacedByDownload(t *testing.T) {
	m := testManager(t, 16)
	data, sum := tinyData(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.ServeContent(w, r, "tiny.gguf", dataTime(), strings.NewReader(string(data)))
	}))
	defer srv.Close()
	tinyCatalog(t, srv.URL, data, sum)
	_ = os.MkdirAll(m.ModelsDir(), 0o755)
	_ = os.WriteFile(filepath.Join(m.ModelsDir(), "tiny.gguf"),
		[]byte("GGUF truncated garbage"), 0o644)
	if err := m.Download("tiny", true); err != nil {
		t.Fatal(err)
	}
	waitDownload(t, m)
	if hits.Load() == 0 {
		t.Fatal("corrupt catalog file was adopted without re-download")
	}
	if m.UsableSelectedFile() != "tiny.gguf" {
		t.Fatalf("repaired model not usable: %q", m.UsableSelectedFile())
	}
}

func TestV77PartDownloadResumes(t *testing.T) {
	m := testManager(t, 16)
	data, sum := tinyData(t)
	half := len(data) / 2
	var rangeHdr atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rangeHdr.Store(r.Header.Get("Range"))
		http.ServeContent(w, r, "tiny.gguf", dataTime(), strings.NewReader(string(data)))
	}))
	defer srv.Close()
	tinyCatalog(t, srv.URL, data, sum)
	_ = os.MkdirAll(m.ModelsDir(), 0o755)
	part := filepath.Join(m.ModelsDir(), "tiny.gguf.part")
	if err := os.WriteFile(part, data[:half], 0o644); err != nil {
		t.Fatal(err)
	}
	// Partial is visible for resume UI.
	partials := m.PartialDownloads()
	if len(partials) != 1 || partials[0]["bytesDone"] != int64(half) {
		t.Fatalf("partials=%v", partials)
	}
	if err := m.Download("tiny", true); err != nil {
		t.Fatal(err)
	}
	waitDownload(t, m)
	want := "bytes=" + itoa(uint64(half)) + "-"
	if got, _ := rangeHdr.Load().(string); got != want {
		t.Fatalf("Range header %q, want %q (resume, not restart)", got, want)
	}
	got, _ := os.ReadFile(filepath.Join(m.ModelsDir(), "tiny.gguf"))
	if string(got) != string(data) {
		t.Fatal("resumed file content mismatch")
	}
}

func TestV77CompletePartInstallsWithoutNetwork(t *testing.T) {
	m := testManager(t, 16)
	data, sum := tinyData(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.ServeContent(w, r, "tiny.gguf", dataTime(), strings.NewReader(string(data)))
	}))
	defer srv.Close()
	tinyCatalog(t, srv.URL, data, sum)
	_ = os.MkdirAll(m.ModelsDir(), 0o755)
	// Crash after download finished, before rename.
	if err := os.WriteFile(filepath.Join(m.ModelsDir(), "tiny.gguf.part"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.Download("tiny", true); err != nil {
		t.Fatal(err)
	}
	waitDownload(t, m)
	if hits.Load() != 0 {
		t.Fatalf("complete .part re-downloaded (%d hits)", hits.Load())
	}
	if m.UsableSelectedFile() != "tiny.gguf" {
		t.Fatalf("complete .part not installed: %q", m.UsableSelectedFile())
	}
}

func TestV77LegacyPartRestoredForResume(t *testing.T) {
	m := testManager(t, 16)
	data, sum := tinyData(t)
	tinyCatalog(t, "http://127.0.0.1:1", data, sum) // no download in this test
	legacy := t.TempDir()
	m.legacyDirs = []string{legacy}
	half := len(data) / 2
	if err := os.WriteFile(filepath.Join(legacy, "tiny.gguf.part"), data[:half], 0o644); err != nil {
		t.Fatal(err)
	}
	m.discoverSync()
	part := filepath.Join(m.ModelsDir(), "tiny.gguf.part")
	fi, err := os.Stat(part)
	if err != nil || fi.Size() != int64(half) {
		t.Fatalf("legacy .part not restored: %v", err)
	}
	if _, err := os.Stat(filepath.Join(legacy, "tiny.gguf.part")); err != nil {
		t.Fatal("legacy .part source must remain")
	}
}

func TestV77PickPrefersSelectedNameAndFittingCatalog(t *testing.T) {
	m := testManager(t, 16)
	now := time.Now()
	cands := []modelCandidate{
		{file: "a.gguf", path: "a", size: 10, mtime: now},
		{file: "b.gguf", path: "b", size: 10, mtime: now.Add(-time.Hour)},
	}
	got, _ := m.pickCandidate(append([]modelCandidate(nil), cands...))
	if got.file != "a.gguf" {
		t.Fatalf("newest should win, got %s", got.file)
	}
	_ = m.setSelected("b.gguf")
	got, _ = m.pickCandidate(append([]modelCandidate(nil), cands...))
	if got.file != "b.gguf" {
		t.Fatalf("config-selected name should win, got %s", got.file)
	}
}
