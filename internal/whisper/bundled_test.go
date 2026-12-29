package whisper

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Regression: the pinned Base hash was 66 chars, so verification could
// never pass and voice never became ready. Every pinned digest must be
// a real 64-char SHA-256.
func TestPinnedHashesAreValidSHA256(t *testing.T) {
	if len(engineSHA256) != 64 {
		t.Fatalf("engine hash len %d", len(engineSHA256))
	}
	if _, err := hex.DecodeString(engineSHA256); err != nil {
		t.Fatal(err)
	}
	for _, m := range modelCatalog {
		if len(m.sha256) != 64 {
			t.Fatalf("model %s hash len %d (want 64)", m.id, len(m.sha256))
		}
		if _, err := hex.DecodeString(m.sha256); err != nil {
			t.Fatalf("model %s hash: %v", m.id, err)
		}
	}
}

// Engine is bundled (small); the model is a separate AppData component
// preserved across updates. EnsureBundled extracts the engine and must
// never touch an existing model file.
func TestEnsureBundledEngineOnlyPreservesModel(t *testing.T) {
	zipBytes := makeZip(t, map[string][]byte{
		"whisper-cli.exe": []byte("fake-engine"),
		"whisper.dll":     []byte("fake-dll"),
	})
	oldZip, oldSize, oldHash := bundledEngineZip, engineSize, engineSHA256
	defer func() {
		bundledEngineZip, engineSize, engineSHA256 = oldZip, oldSize, oldHash
	}()
	bundledEngineZip = zipBytes
	engineSize, engineSHA256 = int64(len(zipBytes)), sha256Hex(zipBytes)
	if len(bundledModel) != 0 {
		t.Fatal("model must not be bundled in the exe")
	}

	m := New(t.TempDir())
	// Pre-existing AppData model (downloaded once, survives updates).
	if err := os.MkdirAll(m.modelsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	spec, _ := findModel("base")
	modelPath := m.modelPath(spec)
	if err := os.WriteFile(modelPath, []byte("user-model"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.EnsureBundled(); err != nil {
		t.Fatal(err)
	}
	if !m.engineReady() {
		t.Fatal("engine not ready after bundled extract")
	}
	got, err := os.ReadFile(modelPath)
	if err != nil || string(got) != "user-model" {
		t.Fatalf("existing model touched: %q %v", got, err)
	}
	// Idempotent.
	if err := m.EnsureBundled(); err != nil {
		t.Fatal(err)
	}
	// Diagnostics: state only, no paths/secrets.
	d := m.DiagnosticsText()
	for _, want := range []string{"bundled=true", "engineReady=true"} {
		if !strings.Contains(d, want) {
			t.Fatalf("diagnostics missing %q:\n%s", want, d)
		}
	}
	if strings.Contains(d, m.dataDir) || strings.Contains(d, "http") {
		t.Fatalf("diagnostics leaks path/url:\n%s", d)
	}
	_ = filepath.Join
}

// Tampered bundled engine must be refused, never installed.
func TestEnsureBundledRejectsTampered(t *testing.T) {
	oldZip := bundledEngineZip
	defer func() { bundledEngineZip = oldZip }()
	bundledEngineZip = []byte("tampered")
	m := New(t.TempDir())
	if err := m.EnsureBundled(); err == nil {
		t.Fatal("tampered bundled engine accepted")
	}
	if m.engineReady() {
		t.Fatal("tampered engine installed")
	}
}

// Pre-v4.9 model in whisper/ migrates to hidden voice/ without
// re-download, and root is the voice folder.
func TestLegacyModelMigratesToVoiceFolder(t *testing.T) {
	dir := t.TempDir()
	legacyModels := filepath.Join(dir, "whisper", "models")
	if err := os.MkdirAll(legacyModels, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyModels, "ggml-base.bin"),
		[]byte("downloaded-once"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(dir)
	if filepath.Base(m.rootDir()) != "voice" {
		t.Fatalf("root=%s", m.rootDir())
	}
	got, err := os.ReadFile(filepath.Join(dir, "voice", "models", "ggml-base.bin"))
	if err != nil || string(got) != "downloaded-once" {
		t.Fatalf("model not migrated: %q %v", got, err)
	}
}
