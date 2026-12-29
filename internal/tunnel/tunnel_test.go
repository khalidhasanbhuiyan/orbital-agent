package tunnel

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func waitForState(t *testing.T, m *Manager, want string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		st := m.Status()
		if st["state"] == want {
			return st
		}
		if st["state"] == "failed" && want != "failed" {
			t.Fatalf("tunnel failed unexpectedly: %v", st["message"])
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for state %q, got %v", want, m.Status())
	return nil
}

// overrideFinder replaces the cloudflared finder for one test.
func overrideFinder(t *testing.T, fn func(string) string) {
	t.Helper()
	orig := findCloudflared
	t.Cleanup(func() { findCloudflared = orig })
	findCloudflared = fn
}

// overridePinned points the pinned download at a test server payload.
func overridePinned(t *testing.T, url string, payload []byte) {
	t.Helper()
	origURL, origSHA := downloadURL, downloadSHA256
	t.Cleanup(func() { downloadURL, downloadSHA256 = origURL, origSHA })
	downloadURL = url
	downloadSHA256 = sha256Hex(payload)
}

func TestPinnedConstants(t *testing.T) {
	if ComponentVersion != "2026.12.2" || ComponentLicense != "Apache-2.0" || SizeMBApprox != 53 {
		t.Fatalf("component identity drifted: %s %s %d", ComponentVersion, ComponentLicense, SizeMBApprox)
	}
	want := "https://github.com/cloudflare/cloudflared/releases/download/2026.12.2/cloudflared-windows-amd64.exe"
	if downloadURL != want {
		t.Fatalf("download URL = %q, want %q", downloadURL, want)
	}
	if downloadSHA256 != "6957105acaf646bd45a85f651057bde93738a7124dc41d6324f8abfe530a7264" {
		t.Fatalf("download sha256 = %q", downloadSHA256)
	}
}

func TestExtractTunnelURL(t *testing.T) {
	cases := []struct {
		line string
		want string
	}{
		{
			"2026-12-23T00:00:00Z INF |  https://brave-otter-1234.trycloudflare.com  |",
			"https://brave-otter-1234.trycloudflare.com",
		},
		{
			"Your quick Tunnel has been created! Visit it at https://abc.trycloudflare.com/",
			"https://abc.trycloudflare.com",
		},
		{
			`{"url":"https://x-y-z.trycloudflare.com"}`,
			"https://x-y-z.trycloudflare.com",
		},
		{"no address here", ""},
		{"https://eviltrycloudflare.com", ""},
		{"https://abc.trycloudflare.com.evil.com/path", ""},
		{"http://abc.trycloudflare.com", ""},
		{"https://trycloudflare.com", ""},
	}
	for _, c := range cases {
		if got := extractTunnelURL(c.line); got != c.want {
			t.Errorf("extractTunnelURL(%q) = %q, want %q", c.line, got, c.want)
		}
	}
}

func TestStatusNeverContainsURL(t *testing.T) {
	overrideFinder(t, func(string) string { return "" })
	m := New(t.TempDir(), 8080)
	// Simulate a ready tunnel with a live address.
	m.mu.Lock()
	m.state = "ready"
	m.message = "Secure tunnel is ready."
	m.publicURL = "https://secret-name-1234.trycloudflare.com"
	m.mu.Unlock()

	if got := m.PublicURL(); got != "https://secret-name-1234.trycloudflare.com" {
		t.Fatalf("PublicURL = %q", got)
	}
	raw, err := json.Marshal(m.Status())
	if err != nil {
		t.Fatal(err)
	}
	s := strings.ToLower(string(raw))
	for _, forbidden := range []string{"trycloudflare", "https://", "secret-name", "url", "token"} {
		if strings.Contains(s, forbidden) {
			t.Fatalf("status leaks %q: %s", forbidden, raw)
		}
	}
	st := m.Status()
	if st["state"] != "ready" || st["sizeMb"] != 53 || st["license"] != "Apache-2.0" {
		t.Fatalf("status fields wrong: %v", st)
	}
}

func TestStartNeedsDownloadWithoutConsent(t *testing.T) {
	overrideFinder(t, func(string) string { return "" })
	m := New(t.TempDir(), 8080)
	err := m.Start(false)
	if !errors.Is(err, ErrNeedsDownload) {
		t.Fatalf("expected ErrNeedsDownload, got %v", err)
	}
	st := m.Status()
	if st["state"] != "needs_download" {
		t.Fatalf("state = %v, want needs_download", st["state"])
	}
	if st["installed"] != false {
		t.Fatalf("installed should be false: %v", st)
	}
	if m.PublicURL() != "" {
		t.Fatalf("PublicURL must be empty before ready")
	}
}

func TestDownloadHashMismatchRejected(t *testing.T) {
	payload := []byte("not really cloudflared")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, binaryName, time.Time{}, bytes.NewReader(payload))
	}))
	defer srv.Close()

	overrideFinder(t, func(string) string { return "" })
	overridePinned(t, srv.URL+"/"+binaryName, payload)
	downloadSHA256 = strings.Repeat("0", 64) // corrupt the pin

	dir := t.TempDir()
	m := New(dir, 8080)
	if err := m.Start(true); err != nil {
		t.Fatal(err)
	}
	st := waitForState(t, m, "failed")
	if !strings.Contains(st["message"].(string), "SHA-256") {
		t.Fatalf("expected SHA-256 failure message, got %q", st["message"])
	}
	if strings.Contains(st["message"].(string), srv.URL) {
		t.Fatalf("failure message leaks download address: %q", st["message"])
	}
	dest := filepath.Join(dir, "tools", binaryName)
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("binary must not be installed after hash mismatch")
	}
	if _, err := os.Stat(dest + ".part"); !os.IsNotExist(err) {
		t.Fatalf("corrupt partial file must be discarded")
	}
}

// fakeCloudflared is a shell script standing in for the real binary: it
// prints a quick-tunnel address to stderr, then stays alive until killed.
const fakeCloudflared = "#!/bin/sh\n" +
	"echo 'INF |  https://brave-otter-1234.trycloudflare.com  |' >&2\n" +
	"sleep 30\n"

func TestStartWithInstalledBinaryAndStop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake binary is a shell script")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "cloudflared")
	if err := os.WriteFile(bin, []byte(fakeCloudflared), 0o755); err != nil {
		t.Fatal(err)
	}
	overrideFinder(t, func(string) string { return bin })

	m := New(dir, 8080)
	if err := m.Start(false); err != nil {
		t.Fatal(err)
	}
	st := waitForState(t, m, "ready")
	if strings.Contains(st["message"].(string), "trycloudflare") {
		t.Fatalf("ready message leaks the address: %q", st["message"])
	}
	if got := m.PublicURL(); got != "https://brave-otter-1234.trycloudflare.com" {
		t.Fatalf("PublicURL = %q", got)
	}
	// Idempotent while ready.
	if err := m.Start(false); err != nil {
		t.Fatalf("second Start while ready: %v", err)
	}

	m.Stop()
	if st := m.Status(); st["state"] != "stopped" {
		t.Fatalf("state after Stop = %v", st["state"])
	}
	if m.PublicURL() != "" {
		t.Fatalf("PublicURL must clear on Stop")
	}
	// Give the monitor goroutine a moment; the generation guard must keep
	// the state at stopped rather than flipping to failed.
	time.Sleep(200 * time.Millisecond)
	if st := m.Status(); st["state"] != "stopped" {
		t.Fatalf("state flipped after Stop: %v (%v)", st["state"], st["message"])
	}
}

func TestStartDownloadsWithConsentThenConnects(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake binary is a shell script")
	}
	payload := []byte(fakeCloudflared)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, binaryName, time.Time{}, bytes.NewReader(payload))
	}))
	defer srv.Close()

	overrideFinder(t, func(string) string { return "" })
	overridePinned(t, srv.URL+"/"+binaryName, payload)

	dir := t.TempDir()
	m := New(dir, 9090)
	if err := m.Start(true); err != nil {
		t.Fatal(err)
	}
	waitForState(t, m, "ready")
	if got := m.PublicURL(); got != "https://brave-otter-1234.trycloudflare.com" {
		t.Fatalf("PublicURL = %q", got)
	}
	dest := filepath.Join(dir, "tools", binaryName)
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("downloaded binary wrong: err=%v equal=%v", err, bytes.Equal(got, payload))
	}
	m.Stop()
}

func TestStartInvalidPort(t *testing.T) {
	overrideFinder(t, func(string) string { return "" })
	m := New(t.TempDir(), 0)
	if err := m.Start(true); err == nil {
		t.Fatalf("expected invalid-port error")
	}
	if st := m.Status(); st["state"] != "failed" {
		t.Fatalf("state = %v, want failed", st["state"])
	}
}

func TestAllowedDownloadURL(t *testing.T) {
	if !allowedDownloadURL(downloadURL) {
		t.Fatalf("pinned URL must be allowed")
	}
	for _, bad := range []string{
		"https://example.com/cloudflared-windows-amd64.exe",
		"http://github.com/cloudflare/cloudflared/releases/download/2026.12.2/cloudflared-windows-amd64.exe",
		downloadURL + "?x=1",
		"",
	} {
		if allowedDownloadURL(bad) {
			t.Fatalf("non-pinned URL must be blocked: %q", bad)
		}
	}
}
