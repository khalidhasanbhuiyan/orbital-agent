package brainpkg

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// Brain v4 (spec 2, orbital-neural-v1) must Inspect/install/select
// and roll back to NB v3.1 (spec 1). Actual release asset used.
func TestV73BrainV4InspectUpdateRollback(t *testing.T) {
	p := filepath.Join("..", "..", "..", "your_files",
		"orbital-brain-release-v4", "orbital-brain-v4.orbitalbrain")
	pkg, err := os.ReadFile(p)
	if err != nil {
		t.Skipf("Brain v4 asset not present: %v", err)
	}
	entry, err := Inspect(p)
	if err != nil {
		t.Fatalf("Inspect(v4): %v", err)
	}
	if entry.Format != "orbital-neural-v1" || entry.Manifest.SpecVersion != 2 ||
		entry.Manifest.Version != "4.0.0" || entry.Manifest.Params != 11_229_900 ||
		entry.Manifest.WeightsFile != "weights.bin" {
		t.Fatalf("v4 entry: %+v manifest=%+v", entry, entry.Manifest)
	}
	// Spec gates stay strict outside the new format.
	if err := ValidateManifest(Manifest{SpecVersion: 2, Name: "x", Format: "gguf"}); err == nil {
		t.Fatal("spec 2 gguf must stay invalid")
	}
	if err := ValidateManifest(Manifest{SpecVersion: 3, Name: "x", Format: "orbital-neural-v1"}); err == nil {
		t.Fatal("spec 3 must ask for app update")
	}
	if err := ValidateManifest(Manifest{SpecVersion: 1, Name: "x", Format: "orbital-neural-v1"}); err == nil {
		t.Fatal("neural format at spec 1 must be invalid")
	}

	// One-click Brain Update installs v4 over a v3.1 install, then
	// rollback returns to v3.1 (NB fallback/rollback preserved).
	serve := func(version, asset string, data []byte) *httptest.Server {
		sum := sha256.Sum256(data)
		mux := http.NewServeMux()
		mux.HandleFunc("/brain-update.json", func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode(BrainUpdateManifest{
				Version: version, Asset: asset,
				Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:]),
			})
		})
		mux.HandleFunc("/"+asset, func(w http.ResponseWriter, r *http.Request) { w.Write(data) })
		return httptest.NewServer(mux)
	}
	m := New(t.TempDir())
	// v7.13 builtin is Brain v5; pre-install v3.1 managed brain to
	// exercise update-to-v4 + rollback exactly as before.
	_ = os.MkdirAll(m.brainDir(), 0o700)
	if err := os.WriteFile(m.managedBrainPath(), makeBrainPkg(t, "3.1.0"), 0o600); err != nil {
		t.Fatal(err)
	}
	if m.InstalledBrainVersion() != "3.1.0" {
		t.Fatalf("preinstall v3.1 version=%s", m.InstalledBrainVersion())
	}
	var srv *httptest.Server

	srv = serve("4.0.0", "orbital-brain-v4.orbitalbrain", pkg)
	defer srv.Close()
	BrainManifestURLForTest, BrainAssetBaseForTest = srv.URL+"/brain-update.json", srv.URL+"/"
	defer func() { BrainManifestURLForTest, BrainAssetBaseForTest = "", "" }()
	st, err := m.UpdateBrain()
	if err != nil || st.CurrentVersion != "4.0.0" || m.InstalledBrainVersion() != "4.0.0" {
		t.Fatalf("install v4: %+v %v version=%s", st, err, m.InstalledBrainVersion())
	}
	if active, ok := m.ActiveEntry(); !ok || active.Format != "orbital-neural-v1" {
		t.Fatalf("active entry after v4 update: %+v ok=%v", active, ok)
	}
	if !st.CanRollback {
		t.Fatal("rollback to v3.1 must be available after v4 install")
	}
	st, err = m.RollbackBrain()
	if err != nil || m.InstalledBrainVersion() != "3.1.0" {
		t.Fatalf("rollback to v3.1: %+v %v version=%s", st, err, m.InstalledBrainVersion())
	}
	if active, ok := m.ActiveEntry(); !ok || active.Format != "orbital" {
		t.Fatalf("active entry after rollback: %+v ok=%v", active, ok)
	}
}
