package whisper

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func makeZip(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// validWAV builds a minimal 16 kHz mono 16-bit PCM WAV.
func validWAV() []byte {
	const sampleRate, channels, bits = 16000, 1, 16
	data := make([]byte, 3200) // 0.1 s of silence
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+len(data)))
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // PCM
	_ = binary.Write(&buf, binary.LittleEndian, uint16(channels))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate*channels*bits/8))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(channels*bits/8))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(bits))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(data)))
	buf.Write(data)
	return buf.Bytes()
}

func waitForDownloadState(t *testing.T, m *Manager, want string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		st := m.Status()
		dl := st["download"].(map[string]any)
		if dl["state"] == want {
			return st
		}
		if dl["state"] == "failed" && want != "failed" {
			t.Fatalf("download failed unexpectedly: %v", dl["message"])
		}
		time.Sleep(10 * time.Millisecond)
	}
	st := m.Status()
	t.Fatalf("timed out waiting for download state %q, got %v", want, st["download"])
	return st
}

// overridePinned swaps the pinned download variables for a test server and
// restores them afterwards. Tests using it must not run in parallel.
func overridePinned(t *testing.T, engineURL string, enginePayload []byte, modelBase string, modelPayload []byte) {
	t.Helper()
	origEngineURL, origEngineSize, origEngineSHA := engineDownloadURL, engineSize, engineSHA256
	origModelBase, origCatalog := modelDownloadBaseURL, modelCatalog
	t.Cleanup(func() {
		engineDownloadURL, engineSize, engineSHA256 = origEngineURL, origEngineSize, origEngineSHA
		modelDownloadBaseURL, modelCatalog = origModelBase, origCatalog
	})
	engineDownloadURL = engineURL
	engineSize = int64(len(enginePayload))
	engineSHA256 = sha256Hex(enginePayload)
	modelDownloadBaseURL = modelBase
	catalog := make([]modelSpec, len(origCatalog))
	copy(catalog, origCatalog)
	for i := range catalog {
		if catalog[i].id == "base" {
			catalog[i].size = int64(len(modelPayload))
			catalog[i].sha256 = sha256Hex(modelPayload)
		}
	}
	modelCatalog = catalog
}

func TestPinnedConstants(t *testing.T) {
	if EngineVersion != "1.9.5" || EngineBuild != "b5454" || EngineLicense != "MIT" || ModelLicense != "MIT" {
		t.Fatalf("engine identity drifted: %s %s %s", EngineVersion, EngineBuild, EngineLicense)
	}
	wantEngineURL := "https://github.com/ggml-org/whisper.cpp/releases/download/b5454/whisper-bin-x64.zip"
	if engineDownloadURL != wantEngineURL {
		t.Fatalf("engine URL = %q, want %q", engineDownloadURL, wantEngineURL)
	}
	if engineSize != 8928640 {
		t.Fatalf("engine size = %d", engineSize)
	}
	if engineSHA256 != "6ba69e3482d7826214f90a6a9c84ca07782aec1e1d0c6a7c30c994fd5d816ccb" {
		t.Fatalf("engine sha256 = %q", engineSHA256)
	}
	wantBase := "https://huggingface.co/ggerganov/whisper.cpp/resolve/5359861c739e955e79d9a303bcbc70fb988958b1/"
	if modelDownloadBaseURL != wantBase {
		t.Fatalf("model base URL = %q, want %q", modelDownloadBaseURL, wantBase)
	}
	base, ok := findModel("base")
	if !ok || base.file != "ggml-base.bin" || base.size != 147951465 ||
		base.sha256 != "60ed5bc3dd14eea856493d334349b405782ddcaf0028d4b5df4088345fba2efe" {
		t.Fatalf("base model pin drifted: %+v", base)
	}
	small, ok := findModel("small")
	if !ok || small.file != "ggml-small.bin" || small.size != 487601967 ||
		small.sha256 != "1be3a9b2063867b937e64e2ec7483364a79917e157fa98c5d94b5c1fffea987b" {
		t.Fatalf("small model pin drifted: %+v", small)
	}
}

func TestStartDownloadConsentRequired(t *testing.T) {
	m := New(t.TempDir())
	if err := m.StartDownload("base", false); !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("expected ErrConsentRequired, got %v", err)
	}
	if err := m.StartDownload("nope", true); err == nil {
		t.Fatalf("expected unknown-model error")
	}
	dl := m.Status()["download"].(map[string]any)
	if dl["state"] != "idle" {
		t.Fatalf("download should stay idle without consent, got %v", dl["state"])
	}
}

func TestStatusHasNoURLOrSHA(t *testing.T) {
	m := New(t.TempDir())
	raw, err := json.Marshal(m.Status())
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	for _, forbidden := range []string{
		"http", "github", "huggingface", "sha", engineSHA256,
		"60ed5bc3", "1be3a9b2", "url",
	} {
		if strings.Contains(strings.ToLower(s), forbidden) {
			t.Fatalf("status leaks %q: %s", forbidden, s)
		}
	}
	st := m.Status()
	if st["engineReady"] != false || st["selected"] != "" {
		t.Fatalf("fresh status wrong: %v", st)
	}
	models := st["models"].([]map[string]any)
	if len(models) != 2 {
		t.Fatalf("expected 2 models, got %d", len(models))
	}
	for _, model := range models {
		for _, key := range []string{"id", "name", "sizeMb", "license", "installed"} {
			if _, ok := model[key]; !ok {
				t.Fatalf("model missing key %q: %v", key, model)
			}
		}
		if model["license"] != "MIT" || model["installed"] != false {
			t.Fatalf("model fields wrong: %v", model)
		}
	}
	if models[0]["sizeMb"] != 148 || models[1]["sizeMb"] != 488 {
		t.Fatalf("sizeMb wrong: %v %v", models[0]["sizeMb"], models[1]["sizeMb"])
	}
	dl := st["download"].(map[string]any)
	if dl["state"] != "idle" || dl["percent"] != 0 {
		t.Fatalf("download status wrong: %v", dl)
	}
}

func TestDownloadHashMismatchRejected(t *testing.T) {
	engineZip := makeZip(t, map[string][]byte{
		"Release/whisper-cli.exe": []byte("fake exe"),
		"Release/whisper.dll":     []byte("fake dll"),
	})
	modelPayload := []byte("fake model bytes")
	mux := http.NewServeMux()
	mux.HandleFunc("/whisper-bin-x64.zip", func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "whisper-bin-x64.zip", time.Time{}, bytes.NewReader(engineZip))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "model", time.Time{}, bytes.NewReader(modelPayload))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	overridePinned(t, srv.URL+"/whisper-bin-x64.zip", engineZip, srv.URL+"/", modelPayload)
	// Corrupt the pinned digest: payload size matches, hash does not.
	engineSHA256 = strings.Repeat("0", 64)

	dir := t.TempDir()
	m := New(dir)
	if err := m.StartDownload("base", true); err != nil {
		t.Fatal(err)
	}
	st := waitForDownloadState(t, m, "failed")
	dl := st["download"].(map[string]any)
	if !strings.Contains(dl["message"].(string), "SHA-256") {
		t.Fatalf("expected SHA-256 failure message, got %q", dl["message"])
	}
	if strings.Contains(dl["message"].(string), srv.URL) {
		t.Fatalf("failure message leaks download address: %q", dl["message"])
	}
	if st["engineReady"] != false {
		t.Fatalf("engine must not be installed after hash mismatch")
	}
	if _, err := os.Stat(filepath.Join(dir, "voice", engineZipName+".part")); !os.IsNotExist(err) {
		t.Fatalf("corrupt partial file must be discarded, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "voice", "models", "ggml-base.bin")); !os.IsNotExist(err) {
		t.Fatalf("model must not be downloaded after engine failure")
	}
}

func TestDownloadHappyPathWithResume(t *testing.T) {
	engineZip := makeZip(t, map[string][]byte{
		"Release/whisper-cli.exe": []byte("fake exe"),
		"Release/whisper.dll":     []byte("fake dll"),
		"Release/other.exe":       []byte("must be skipped"),
		"README.md":               []byte("must be skipped"),
	})
	modelPayload := bytes.Repeat([]byte("model-data-"), 500)
	sawRange := false
	mux := http.NewServeMux()
	mux.HandleFunc("/whisper-bin-x64.zip", func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "whisper-bin-x64.zip", time.Time{}, bytes.NewReader(engineZip))
	})
	mux.HandleFunc("/ggml-base.bin", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			sawRange = true
		}
		http.ServeContent(w, r, "ggml-base.bin", time.Time{}, bytes.NewReader(modelPayload))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	overridePinned(t, srv.URL+"/whisper-bin-x64.zip", engineZip, srv.URL+"/", modelPayload)

	dir := t.TempDir()
	// Pre-seed a partial model download to exercise Range resume.
	modelsDir := filepath.Join(dir, "voice", "models")
	if err := os.MkdirAll(modelsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	half := len(modelPayload) / 2
	if err := os.WriteFile(filepath.Join(modelsDir, "ggml-base.bin.part"), modelPayload[:half], 0o644); err != nil {
		t.Fatal(err)
	}

	m := New(dir)
	if err := m.StartDownload("base", true); err != nil {
		t.Fatal(err)
	}
	st := waitForDownloadState(t, m, "done")
	if !sawRange {
		t.Fatalf("expected a Range resume request for the model")
	}
	if st["engineReady"] != true || st["selected"] != "base" {
		t.Fatalf("status after download wrong: %v", st)
	}
	dl := st["download"].(map[string]any)
	if dl["percent"] != 100 || dl["model"] != "base" {
		t.Fatalf("download status wrong: %v", dl)
	}
	for _, name := range []string{"whisper-cli.exe", "whisper.dll"} {
		if _, err := os.Stat(filepath.Join(dir, "voice", name)); err != nil {
			t.Fatalf("expected %s installed: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "voice", "other.exe")); !os.IsNotExist(err) {
		t.Fatalf("non-whisper executables must not be installed")
	}
	got, err := os.ReadFile(filepath.Join(modelsDir, "ggml-base.bin"))
	if err != nil || !bytes.Equal(got, modelPayload) {
		t.Fatalf("model bytes wrong: err=%v equal=%v", err, bytes.Equal(got, modelPayload))
	}
	sel, err := os.ReadFile(filepath.Join(dir, "voice", "selected-model.txt"))
	if err != nil || strings.TrimSpace(string(sel)) != "base" {
		t.Fatalf("selected-model.txt wrong: %q err=%v", sel, err)
	}
	models := st["models"].([]map[string]any)
	if models[0]["installed"] != true || models[1]["installed"] != false {
		t.Fatalf("installed flags wrong: %v", models)
	}
}

func TestCancelDownload(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	payload := []byte("never arrives")
	overridePinned(t, srv.URL+"/whisper-bin-x64.zip", payload, srv.URL+"/", payload)

	m := New(t.TempDir())
	if err := m.StartDownload("base", true); err != nil {
		t.Fatal(err)
	}
	m.CancelDownload()
	waitForDownloadState(t, m, "cancelled")
}

func TestExtractEngineZipTraversalRejected(t *testing.T) {
	for _, evil := range []string{
		"../evil.dll",
		"Release/../../evil.dll",
		"/abs/evil.dll",
		`..\evil.dll`,
		`C:\evil.dll`,
	} {
		dir := t.TempDir()
		zipBytes := makeZip(t, map[string][]byte{
			"whisper-cli.exe": []byte("exe"),
			evil:              []byte("evil"),
		})
		zipPath := filepath.Join(dir, "engine.zip")
		if err := os.WriteFile(zipPath, zipBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		dest := filepath.Join(dir, "dest")
		if err := extractEngineZip(zipPath, dest); err == nil {
			t.Fatalf("expected traversal rejection for %q", evil)
		}
		if _, err := os.Stat(filepath.Join(dir, "evil.dll")); !os.IsNotExist(err) {
			t.Fatalf("traversal entry %q escaped the destination", evil)
		}
		if _, err := os.Stat(filepath.Join(dest, "whisper-cli.exe")); !os.IsNotExist(err) {
			t.Fatalf("nothing may be installed from a rejected archive (%q)", evil)
		}
	}
}

func TestExtractEngineZipMissingExe(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "engine.zip")
	if err := os.WriteFile(zipPath, makeZip(t, map[string][]byte{
		"whisper.dll": []byte("dll only"),
	}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := extractEngineZip(zipPath, filepath.Join(dir, "dest")); err == nil {
		t.Fatalf("expected error when whisper-cli.exe is absent")
	}
}

func TestTranscribeMissingEngine(t *testing.T) {
	m := New(t.TempDir())
	_, err := m.Transcribe(validWAV(), "en")
	if err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("expected clear not-installed error, got %v", err)
	}
}

func TestTranscribeValidation(t *testing.T) {
	m := New(t.TempDir())
	if _, err := m.Transcribe([]byte("not a wav"), "en"); err == nil ||
		!strings.Contains(err.Error(), "WAV") {
		t.Fatalf("expected WAV validation error, got %v", err)
	}
	if _, err := m.Transcribe(make([]byte, maxWAVBytes+1), "en"); err == nil ||
		!strings.Contains(err.Error(), "too large") {
		t.Fatalf("expected size-cap error, got %v", err)
	}
	if _, err := m.Transcribe(validWAV(), "fr"); err == nil ||
		!strings.Contains(err.Error(), "unsupported language") {
		t.Fatalf("expected language error, got %v", err)
	}
	// Truncated data chunk.
	wav := validWAV()
	if _, err := m.Transcribe(wav[:len(wav)-100], "auto"); err == nil {
		t.Fatalf("expected truncated WAV error")
	}
}

func TestAllowedDownloadURL(t *testing.T) {
	if !allowedDownloadURL(engineDownloadURL) {
		t.Fatalf("pinned engine URL must be allowed")
	}
	base, _ := findModel("base")
	if !allowedDownloadURL(base.downloadURL()) {
		t.Fatalf("pinned model URL must be allowed")
	}
	for _, bad := range []string{
		"https://example.com/whisper-bin-x64.zip",
		"http://github.com/ggml-org/whisper.cpp/releases/download/b5454/whisper-bin-x64.zip",
		engineDownloadURL + "?x=1",
		"",
	} {
		if allowedDownloadURL(bad) {
			t.Fatalf("non-pinned URL must be blocked: %q", bad)
		}
	}
}
