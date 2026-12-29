package brainpkg

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeBrainPkg(t *testing.T, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	mf := fmt.Sprintf(`{"specVersion":1,"name":"Orbital Brain v2","version":%q,"author":"test","format":"orbital","capabilities":{"languages":["en","bn"]},"modelFile":"model.json"}`, version)
	for name, data := range map[string]string{"manifest.json": mf, "model.json": `{"version":2}`} {
		w, _ := zw.Create(name)
		w.Write([]byte(data))
	}
	zw.Close()
	return buf.Bytes()
}

func TestBrainUpdateApplyRollback(t *testing.T) {
	pkg := makeBrainPkg(t, "5.1.0")
	sum := sha256.Sum256(pkg)
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/brain-update.json", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(BrainUpdateManifest{
			Version: "5.1.0", Asset: "orbital-brain-v5.1.orbitalbrain",
			Size: int64(len(pkg)), SHA256: hex.EncodeToString(sum[:]), Notes: "Arena knowledge",
		})
	})
	mux.HandleFunc("/orbital-brain-v5.1.orbitalbrain", func(w http.ResponseWriter, r *http.Request) {
		w.Write(pkg)
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()
	BrainManifestURLForTest = srv.URL + "/brain-update.json"
	BrainAssetBaseForTest = srv.URL + "/"
	defer func() { BrainManifestURLForTest, BrainAssetBaseForTest = "", "" }()

	m := New(t.TempDir())
	if m.InstalledBrainVersion() != BuiltinBrainVersion {
		t.Fatal("builtin version expected")
	}
	st := m.CheckBrainUpdate()
	if !st.Available || st.LatestVersion != "5.1.0" {
		t.Fatalf("check: %+v", st)
	}
	st, err := m.ApplyBrainUpdate()
	if err != nil || st.CurrentVersion != "5.1.0" || m.InstalledBrainVersion() != "5.1.0" {
		t.Fatalf("apply: %+v %v", st, err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(m.path), "brains", "orbital-brain.orbitalbrain")); err != nil {
		t.Fatal("managed brain missing")
	}
	// Second apply is a no-op up-to-date.
	st, err = m.ApplyBrainUpdate()
	if err != nil || st.Available {
		t.Fatalf("reapply: %+v %v", st, err)
	}
}

func TestBrainUpdateHashMismatchRefused(t *testing.T) {
	pkg := makeBrainPkg(t, "9.9.9")
	mux := http.NewServeMux()
	mux.HandleFunc("/brain-update.json", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(BrainUpdateManifest{
			Version: "9.9.9", Asset: "b.orbitalbrain", Size: int64(len(pkg)),
			SHA256: "0000000000000000000000000000000000000000000000000000000000000000",
		})
	})
	mux.HandleFunc("/b.orbitalbrain", func(w http.ResponseWriter, r *http.Request) { w.Write(pkg) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	BrainManifestURLForTest = srv.URL + "/brain-update.json"
	BrainAssetBaseForTest = srv.URL + "/"
	defer func() { BrainManifestURLForTest, BrainAssetBaseForTest = "", "" }()

	m := New(t.TempDir())
	if _, err := m.ApplyBrainUpdate(); err == nil {
		t.Fatal("hash mismatch must refuse install")
	}
	if m.InstalledBrainVersion() != BuiltinBrainVersion {
		t.Fatal("builtin must remain after refused install")
	}
}

func TestBrainUpdateCheckErrorNotUpToDate(t *testing.T) {
	BrainManifestURLForTest = "http://127.0.0.1:1/brain-update.json"
	defer func() { BrainManifestURLForTest = "" }()
	st := New(t.TempDir()).CheckBrainUpdate()
	if st.State != "error" || st.Available {
		t.Fatalf("error must not masquerade as up_to_date: %+v", st)
	}
}

// v5.5 one-click: check -> download -> verify -> auto-install ->
// confirm latest; second click confirms already-latest; failure
// never reports latest.
func TestBrainUpdateOneClick(t *testing.T) {
	pkg := makeBrainPkg(t, "5.1.0")
	sum := sha256.Sum256(pkg)
	mux := http.NewServeMux()
	mux.HandleFunc("/brain-update.json", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(BrainUpdateManifest{
			Version: "5.1.0", Asset: "b.orbitalbrain",
			Size: int64(len(pkg)), SHA256: hex.EncodeToString(sum[:]),
		})
	})
	mux.HandleFunc("/b.orbitalbrain", func(w http.ResponseWriter, r *http.Request) { w.Write(pkg) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	BrainManifestURLForTest = srv.URL + "/brain-update.json"
	BrainAssetBaseForTest = srv.URL + "/"
	defer func() { BrainManifestURLForTest, BrainAssetBaseForTest = "", "" }()

	m := New(t.TempDir())
	st, err := m.UpdateBrain()
	if err != nil || st.CurrentVersion != "5.1.0" || m.InstalledBrainVersion() != "5.1.0" {
		t.Fatalf("one-click install: %+v %v", st, err)
	}
	if !strings.Contains(st.Message, "updated to v5.1.0") || !strings.Contains(st.Message, "latest") {
		t.Fatalf("confirm latest message: %q", st.Message)
	}
	if st.Phase != "done" || st.Percent != 100 {
		t.Fatalf("progress done: %+v", st)
	}
	st, err = m.UpdateBrain()
	if err != nil || st.State != "up_to_date" || !strings.Contains(st.Message, "already the latest") {
		t.Fatalf("already latest: %+v %v", st, err)
	}
	BrainManifestURLForTest = "http://127.0.0.1:1/brain-update.json"
	st, err = m.UpdateBrain()
	if err == nil || st.State != "error" || strings.Contains(st.Message, "latest") && !strings.Contains(st.Message, "failed") {
		t.Fatalf("error must be plain, never false latest: %+v %v", st, err)
	}
}
