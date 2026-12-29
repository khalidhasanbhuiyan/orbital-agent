package brainpkg

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidBrainManifestV75(t *testing.T) {
	good := BrainUpdateManifest{Version: "4.1.0", Asset: "orbital-brain-v4.1.orbitalbrain", Size: 10, SHA256: strings.Repeat("a", 64)}
	if !validBrainManifest(good) {
		t.Fatal("good manifest")
	}
	for _, bad := range []BrainUpdateManifest{
		{Version: "4.1.0/../../x", Asset: good.Asset, Size: 10, SHA256: good.SHA256},
		{Version: "4.1.0", Asset: "%2e%2e%2fbrain.orbitalbrain", Size: 10, SHA256: good.SHA256},
		{Version: "4.1.0", Asset: `..\brain.orbitalbrain`, Size: 10, SHA256: good.SHA256},
		{Version: "4.1.0", Asset: "brain.zip", Size: 10, SHA256: good.SHA256},
		{Version: "4.1.0", Asset: good.Asset, Size: 0, SHA256: good.SHA256},
		{Version: "4.1.0", Asset: good.Asset, Size: 10, SHA256: strings.Repeat("z", 64)},
	} {
		if validBrainManifest(bad) {
			t.Errorf("must reject %+v", bad)
		}
	}
}

func TestInspectZipDuplicateRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "b.orbitalbrain")
	f, _ := os.Create(path)
	zw := zip.NewWriter(f)
	for i := 0; i < 2; i++ {
		w, _ := zw.Create("manifest.json")
		_, _ = w.Write([]byte(`{"format":"orbital","name":"x","version":"1.0.0"}`))
	}
	_ = zw.Close()
	_ = f.Close()
	if _, _, err := inspectZip(path); err == nil {
		t.Fatal("duplicate manifest must reject")
	}
}

func TestVerifyEntryTampered(t *testing.T) {
	path := filepath.Join(t.TempDir(), "b.orbitalbrain")
	_ = os.WriteFile(path, []byte("original"), 0o600)
	e := Entry{Path: path, SHA256: strings.Repeat("0", 64)}
	if VerifyEntry(e) {
		t.Fatal("tampered/mismatched must fail closed")
	}
	if VerifyEntry(Entry{Path: path}) {
		t.Fatal("empty SHA must fail closed")
	}
}
