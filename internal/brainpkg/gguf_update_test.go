package brainpkg

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func fakeGGUF(size int) []byte {
	b := make([]byte, size)
	copy(b, "GGUF")
	for i := 4; i < size; i++ {
		b[i] = byte(i % 251)
	}
	return b
}

func ggufServer(t *testing.T, pkg []byte, version string, rangeOK bool) *httptest.Server {
	t.Helper()
	sum := sha256.Sum256(pkg)
	mux := http.NewServeMux()
	mux.HandleFunc("/brain-update.json", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(BrainUpdateManifest{
			Version: version, Asset: "orbital-brain-v6.gguf",
			Size: int64(len(pkg)), SHA256: hex.EncodeToString(sum[:]),
			Format: FormatGGUF, MinAppVersion: "7.22.0",
			Params: "1.7B", Quant: "Q4_K_M", Notes: "Brain v6",
		})
	})
	mux.HandleFunc("/orbital-brain-v6.gguf", func(w http.ResponseWriter, r *http.Request) {
		if rangeOK {
			if rg := r.Header.Get("Range"); strings.HasPrefix(rg, "bytes=") {
				start, _ := strconv.Atoi(strings.TrimSuffix(
					strings.TrimPrefix(rg, "bytes="), "-"))
				if start > 0 && start < len(pkg) {
					w.Header().Set("Content-Range",
						"bytes "+strconv.Itoa(start)+"-"+
							strconv.Itoa(len(pkg)-1)+"/"+strconv.Itoa(len(pkg)))
					w.WriteHeader(http.StatusPartialContent)
					w.Write(pkg[start:])
					return
				}
			}
		}
		w.Write(pkg)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	BrainManifestURLForTest = srv.URL + "/brain-update.json"
	BrainAssetBaseForTest = srv.URL + "/"
	t.Cleanup(func() { BrainManifestURLForTest, BrainAssetBaseForTest = "", "" })
	return srv
}

func TestGGUFBrainUpdateResumeRollback(t *testing.T) {
	pkg := fakeGGUF(300000)
	ggufServer(t, pkg, "6.0.0", true)
	m := New(t.TempDir())
	// Simulate an interrupted download: half the file in .part.
	if err := os.MkdirAll(m.brainDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	part := m.ggufBrainPath() + ggufBrainPartSuffix
	if err := os.WriteFile(part, pkg[:150000], 0o600); err != nil {
		t.Fatal(err)
	}
	st := m.CheckBrainUpdate()
	if !st.Available || st.LatestVersion != "6.0.0" {
		t.Fatalf("check: %+v", st)
	}
	st, err := m.ApplyBrainUpdate()
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if st.CurrentVersion != "6.0.0" || m.InstalledBrainVersion() != "6.0.0" {
		t.Fatalf("installed: %+v %s", st, m.InstalledBrainVersion())
	}
	meta, path, ok := m.ActiveGGUFBrain()
	if !ok || meta.Version != "6.0.0" || filepath.Base(path) != ggufBrainFile {
		t.Fatalf("active: %+v %s %v", meta, path, ok)
	}
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Fatal(".part must be renamed away after install")
	}
	// Rollback returns to builtin v5 instantly, file kept.
	st, err = m.RollbackBrain()
	if err != nil || st.CurrentVersion != BuiltinBrainVersion {
		t.Fatalf("rollback: %+v %v", st, err)
	}
	if _, _, ok := m.ActiveGGUFBrain(); ok {
		t.Fatal("gguf must be inactive after rollback")
	}
	// Re-update re-activates without re-download (hash verified).
	st, err = m.ApplyBrainUpdate()
	if err != nil || st.CurrentVersion != "6.0.0" {
		t.Fatalf("re-apply: %+v %v", st, err)
	}
}

func TestGGUFBrainHashMismatchNeverInstalls(t *testing.T) {
	pkg := fakeGGUF(100000)
	ggufServer(t, pkg, "6.0.0", true)
	// Corrupt the served hash by using a different manifest: point
	// at a server whose asset bytes differ from the manifest size.
	m := New(t.TempDir())
	if err := os.MkdirAll(m.brainDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	bad := fakeGGUF(100000)
	bad[500] ^= 0xff
	part := m.ggufBrainPath() + ggufBrainPartSuffix
	// Full-size wrong .part: download is skipped as complete, then
	// hash verify must reject and remove it, never activate.
	if err := os.WriteFile(part, bad, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ApplyBrainUpdate(); err == nil {
		t.Fatal("hash mismatch must fail")
	}
	if _, _, ok := m.ActiveGGUFBrain(); ok {
		t.Fatal("corrupt brain must not activate")
	}
	if m.InstalledBrainVersion() != BuiltinBrainVersion {
		t.Fatal("working brain must stay")
	}
}

func TestBrainManifestCapsFormatAware(t *testing.T) {
	sha := strings.Repeat("a", 64)
	legacy := BrainUpdateManifest{Version: "5.1.0",
		Asset: "orbital-brain.orbitalbrain", Size: 100 << 20, SHA256: sha}
	if validBrainManifest(legacy) {
		t.Fatal("legacy package over 64 MiB must be rejected")
	}
	gguf := BrainUpdateManifest{Version: "6.0.0",
		Asset: "orbital-brain-v6.gguf", Size: 1100 << 20, SHA256: sha,
		Format: FormatGGUF}
	if !validBrainManifest(gguf) {
		t.Fatal("gguf brain ~1.1 GB must be accepted")
	}
	gguf.Size = 3 << 30
	if validBrainManifest(gguf) {
		t.Fatal("gguf brain over 2 GiB must be rejected")
	}
	gguf.Size = 1100 << 20
	gguf.Asset = "evil.orbitalbrain"
	if validBrainManifest(gguf) {
		t.Fatal("gguf format with non-gguf asset must be rejected")
	}
	legacy.Size = 50 << 20
	legacy.Format = "unknown"
	if validBrainManifest(legacy) {
		t.Fatal("unknown format must be rejected")
	}
}
