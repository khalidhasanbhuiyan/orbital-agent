package llm

import (
	"context"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"orbital-agent/internal/config"
)

func testManager(t *testing.T, ramGB float64) *Manager {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	store := config.NewStoreAt(t.TempDir())
	m := NewManager(store, ramGB)
	m.root = t.TempDir()
	m.legacyDirs = []string{} // isolate from this machine's real dirs
	return m
}

// writeGGUF writes a minimal valid GGUF v3 header with metadata.
func writeGGUF(t *testing.T, path, name string) {
	t.Helper()
	var b []byte
	u32 := func(v uint32) { var x [4]byte; binary.LittleEndian.PutUint32(x[:], v); b = append(b, x[:]...) }
	u64 := func(v uint64) { var x [8]byte; binary.LittleEndian.PutUint64(x[:], v); b = append(b, x[:]...) }
	str := func(s string) { u64(uint64(len(s))); b = append(b, s...) }
	b = append(b, []byte("GGUF")...)
	u32(3)
	u64(0) // tensors
	u64(4) // kv
	str("general.architecture")
	u32(8)
	str("qwen2")
	str("general.name")
	u32(8)
	str(name)
	str("general.file_type")
	u32(4)
	u32(15) // Q4_K_M
	str("qwen2.context_length")
	u32(4)
	u32(32768)
	b = append(b, make([]byte, 1<<20)...) // padding like weights
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestGGUFParseAndReject(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "m.gguf")
	writeGGUF(t, p, "Test Model")
	meta, err := parseGGUF(p)
	if err != nil || meta.Name != "Test Model" || meta.Quant != "Q4_K_M" || meta.ContextLen != 32768 {
		t.Fatalf("meta=%+v err=%v", meta, err)
	}
	bad := filepath.Join(dir, "bad.gguf")
	_ = os.WriteFile(bad, []byte("NOPE not gguf"), 0o644)
	if _, err := parseGGUF(bad); err == nil {
		t.Fatal("bad gguf accepted")
	}
}

func TestCatalogFitRAM(t *testing.T) {
	if got := recommendedID(21.2); got != "qwen2.5-14b" && got != "llama3.1-8b" && got != "qwen2.5-7b" {
		t.Fatalf("21GB recommended=%s", got)
	}
	if got := recommendedID(8); got != "gemma3-4b" && got != "qwen2.5-3b" {
		t.Fatalf("8GB recommended=%s", got)
	}
	e, _ := catalogByID("qwen2.5-14b")
	if fitFor(e, 8) != "too-big" {
		t.Fatal("14B on 8GB must be too-big")
	}
	for _, c := range Catalog {
		if c.Size <= 0 || len(c.SHA256) != 64 || !strings.HasPrefix(c.URL, "https://") {
			t.Fatalf("catalog entry incomplete: %+v", c)
		}
	}
}

func TestDownloadConsentVerifySelectDelete(t *testing.T) {
	m := testManager(t, 21.2)
	if err := m.Download("qwen2.5-0.5b", false); err == nil {
		t.Fatal("download without consent accepted")
	}
	// Fake catalog file served locally with matching size+hash:
	// shrink a catalog entry copy via direct runDownload is not
	// possible (const catalog), so test the HTTP+verify path with
	// a tiny entry injected by swapping Catalog temporarily.
	orig := Catalog
	defer func() { Catalog = orig }()
	src := filepath.Join(t.TempDir(), "tiny.gguf")
	writeGGUF(t, src, "Tiny")
	data, _ := os.ReadFile(src)
	sum, _ := hashFile(src)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "tiny.gguf", dataTime(), strings.NewReader(string(data)))
	}))
	defer srv.Close()
	Catalog = []CatalogEntry{{ID: "tiny", Name: "Tiny", Size: int64(len(data)),
		File: "tiny.gguf", URL: srv.URL + "/tiny.gguf", SHA256: sum}}
	if err := m.Download("tiny", true); err != nil {
		t.Fatal(err)
	}
	deadline := 0
	for {
		st := m.Status()["downloading"].(*DownloadState)
		if st.State == "done" {
			break
		}
		if st.State == "error" {
			t.Fatalf("download error: %s", st.Error)
		}
		deadline++
		if deadline > 200 {
			t.Fatal("download timeout")
		}
		sleepMS(10)
	}
	if m.SelectedFile() != "tiny.gguf" {
		t.Fatalf("selected=%q", m.SelectedFile())
	}
	inst := m.Installed()
	if len(inst) != 1 || !inst[0].Selected || inst[0].Name != "Tiny" {
		t.Fatalf("installed=%+v", inst)
	}
	// Delete frees space + clears selection.
	if err := m.Delete("tiny.gguf"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(m.ModelsDir(), "tiny.gguf")); !os.IsNotExist(err) {
		t.Fatal("model file still exists after delete")
	}
	if m.SelectedFile() != "" {
		t.Fatal("selection not cleared")
	}
}

func TestAddOwnValidates(t *testing.T) {
	m := testManager(t, 16)
	if _, err := m.AddOwn(filepath.Join(t.TempDir(), "nope.gguf")); err == nil {
		t.Fatal("missing file accepted")
	}
	bad := filepath.Join(t.TempDir(), "bad.gguf")
	_ = os.WriteFile(bad, make([]byte, 2<<20), 0o644)
	if _, err := m.AddOwn(bad); err == nil {
		t.Fatal("non-GGUF accepted")
	}
	good := filepath.Join(t.TempDir(), "mine.gguf")
	writeGGUF(t, good, "Mine")
	base, err := m.AddOwn(good)
	if err != nil || base != "mine.gguf" || m.SelectedFile() != "mine.gguf" {
		t.Fatalf("add own: %q %v sel=%q", base, err, m.SelectedFile())
	}
	if _, err := os.Stat(good); err != nil {
		t.Fatal("original file must be untouched")
	}
	// Traversal in select/delete is contained to models dir.
	if err := m.Delete("../../etc/passwd.gguf"); err == nil {
		// Base name only; file does not exist in models -> error expected
		t.Fatal("traversal delete should fail")
	}
}

func TestChatNoModelHonestError(t *testing.T) {
	m := testManager(t, 16)
	_, err := m.ChatStream(context.Background(), "sys", nil, "hi", nil)
	if err == nil || !strings.Contains(err.Error(), "no local model") {
		t.Fatalf("err=%v", err)
	}
}

func TestExtractZipSafeTraversal(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "e.zip")
	f, _ := os.Create(zipPath)
	zw := newZipWriter(f)
	_ = zwAdd(zw, "../evil.txt", "x")
	_ = zwAdd(zw, "llama-server.exe", "bin")
	_ = zw.Close()
	_ = f.Close()
	out := filepath.Join(dir, "out")
	if err := extractZipSafe(zipPath, out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "evil.txt")); !os.IsNotExist(err) {
		t.Fatal("zip traversal escaped")
	}
	if _, err := os.Stat(filepath.Join(out, "evil.txt")); err != nil {
		t.Fatal("flat file should land inside dest")
	}
}
