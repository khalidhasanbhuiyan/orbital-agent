package brainpkg

import (
	"archive/zip"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeManifest(t *testing.T, dir string, mf Manifest) {
	t.Helper()
	data, _ := json.Marshal(mf)
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRawInferenceAndRegistry(t *testing.T) {
	dir := t.TempDir()
	model := filepath.Join(dir, "my-brain.gguf")
	if err := os.WriteFile(model, append([]byte("GGUF"), make([]byte, 4092)...), 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(t.TempDir())
	entry, err := m.Add(model)
	if err != nil {
		t.Fatal(err)
	}
	if entry.Format != "gguf" || entry.Manifest.SpecVersion != 1 || entry.SHA256 == "" {
		t.Fatalf("raw inference %+v", entry)
	}
	if err := m.Select(entry.ID); err != nil {
		t.Fatal(err)
	}
	// Persisted registry reloads.
	m2 := New(filepath.Dir(m.path))
	if len(m2.List()) != 1 || m2.ActiveID() != entry.ID {
		t.Fatal("registry must persist add/select")
	}
	if err := m2.Select(""); err != nil { // Orbital Core fallback
		t.Fatal(err)
	}
	if err := m2.Remove(entry.ID); err != nil {
		t.Fatal(err)
	}
	if len(m2.List()) != 0 {
		t.Fatal("remove failed")
	}
	if _, err := os.Stat(model); err != nil {
		t.Fatal("remove must never delete user file")
	}
}

func TestManifestCompatInvalidTraversal(t *testing.T) {
	if err := ValidateManifest(Manifest{SpecVersion: 2, Name: "x", Format: "gguf"}); err == nil {
		t.Fatal("specVersion>1 must be incompatible")
	}
	if err := ValidateManifest(Manifest{SpecVersion: 1, Name: "x", Format: "exe"}); err == nil {
		t.Fatal("unknown format must fail")
	}
	if err := ValidateManifest(Manifest{SpecVersion: 1, Name: "x", Format: "gguf", Entrypoint: "../evil"}); err == nil {
		t.Fatal("entrypoint traversal must fail")
	}
	if err := ValidateManifest(Manifest{SpecVersion: 1, Name: "x", Format: "onnx", ModelFile: "/etc/passwd"}); err == nil {
		t.Fatal("absolute modelFile must fail")
	}
	// Folder package ok.
	dir := t.TempDir()
	writeManifest(t, dir, Manifest{SpecVersion: 1, Name: "FolderBrain", Version: "1", Format: "orbital",
		License: "MIT", ModelFile: "model.gguf",
		Capabilities: Capabilities{Vision: true, Languages: []string{"bn", "en"}}})
	_ = os.WriteFile(filepath.Join(dir, "model.gguf"), append([]byte("GGUF"), make([]byte, 2044)...), 0o644)
	entry, err := Inspect(dir)
	if err != nil || entry.Manifest.License != "MIT" || !entry.Manifest.Capabilities.Vision {
		t.Fatalf("folder inspect %+v %v", entry, err)
	}
	// Invalid type / missing.
	if _, err := Inspect(filepath.Join(dir, "nope.gguf")); err == nil {
		t.Fatal("missing file must fail")
	}
	bad := filepath.Join(dir, "x.exe")
	_ = os.WriteFile(bad, make([]byte, 2048), 0o644)
	if _, err := Inspect(bad); err == nil {
		t.Fatal("exe must fail")
	}
}

func TestZipPackageAndTraversalReject(t *testing.T) {
	dir := t.TempDir()
	makeZip := func(name string, entries map[string]string) string {
		path := filepath.Join(dir, name)
		f, _ := os.Create(path)
		zw := zip.NewWriter(f)
		for n, body := range entries {
			w, _ := zw.Create(n)
			_, _ = w.Write([]byte(body))
		}
		_ = zw.Close()
		_ = f.Close()
		return path
	}
	mf, _ := json.Marshal(Manifest{SpecVersion: 1, Name: "ZipBrain", Format: "gguf", ModelFile: "model.gguf"})
	good := makeZip("good.orbitalbrain", map[string]string{
		"manifest.json": string(mf), "model.gguf": strings.Repeat("x", 2048),
	})
	if entry, err := Inspect(good); err != nil || entry.Name != "ZipBrain" {
		t.Fatalf("zip inspect %+v %v", entry, err)
	}
	evil := makeZip("evil.orbitalbrain", map[string]string{
		"manifest.json": string(mf), "../evil.gguf": "x", "model.gguf": strings.Repeat("x", 2048),
	})
	if _, err := Inspect(evil); err == nil {
		t.Fatal("zip traversal entry must be rejected")
	}
	noManifest := makeZip("bad.zip", map[string]string{"model.gguf": "x"})
	if _, err := Inspect(noManifest); err == nil {
		t.Fatal("zip without manifest must fail")
	}
}

func TestAdapterHonestRuntimeMissing(t *testing.T) {
	a := &OpenAICompatAdapter{}
	if a.Health().OK {
		t.Fatal("no runtime must not claim ready")
	}
	if _, err := a.ChatPlan(ChatRequest{}); err == nil {
		t.Fatal("chat without runtime must error honestly")
	}
	s := &SidecarAdapter{}
	if err := s.Load(Entry{}); err == nil || !strings.Contains(err.Error(), "runtime") {
		t.Fatal("sidecar stub must be honest")
	}
}

func TestMagicAndSHASelectRecheck(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "fake.gguf")
	_ = os.WriteFile(fake, []byte("not a gguf model at all, padding padding"), 0o644)
	if _, err := Inspect(fake); err == nil {
		t.Fatal("fake gguf magic must be rejected")
	}
	real := filepath.Join(dir, "real.gguf")
	_ = os.WriteFile(real, append([]byte("GGUF"), make([]byte, 4092)...), 0o644)
	m := New(t.TempDir())
	e, err := m.Add(real)
	if err != nil {
		t.Fatal(err)
	}
	if e.Format == "gguf" && e.Status == "" {
		t.Fatal("honest status required")
	}
	_ = os.WriteFile(real, append([]byte("GGUF"), make([]byte, 5000)...), 0o644)
	if err := m.Select(e.ID); err == nil {
		t.Fatal("changed file SHA must block select")
	}
}
