package tunnel

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Fake tunnel tests: success / failure / timeout / needs_download /
// planted unverified binary refused. verifyReachable is stubbed because
// the fake trycloudflare URL does not exist.
func TestMain(m *testing.M) {
	// Existing fake-binary tests print a fake URL; health check stubbed.
	verifyReachable = func(ctx context.Context, url string) bool { return true }
	verifyReachableDiag = func(ctx context.Context, url string, diag func(string)) bool { return true }
	findSSH = func() string { return "" } // v4.6: no real SSH in tests
	findTailscale = func() string { return "" }
	os.Exit(m.Run())
}

func stubVerify(t *testing.T, ok bool) {
	t.Helper()
	orig, origD := verifyReachable, verifyReachableDiag
	verifyReachable = func(ctx context.Context, url string) bool { return ok }
	verifyReachableDiag = func(ctx context.Context, url string, diag func(string)) bool { return ok }
	t.Cleanup(func() { verifyReachable, verifyReachableDiag = orig, origD })
}

func fakeBinary(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell fake binary is unix-only")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "cloudflared")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFakeTunnelSuccess(t *testing.T) {
	stubVerify(t, true)
	bin := fakeBinary(t, `echo "INF | https://brave-otter-1234.trycloudflare.com |" >&2; sleep 5`)
	overrideFinder(t, func(string) string { return bin })
	m := New(t.TempDir(), 47891)
	var states []string
	m.SetStateCallback(func(s string) { states = append(states, s) })
	if err := m.Start(false); err != nil {
		t.Fatal(err)
	}
	// Async: returns immediately in connecting, then ready.
	waitForState(t, m, "ready")
	if m.PublicURL() != "https://brave-otter-1234.trycloudflare.com" {
		t.Fatalf("public url %q", m.PublicURL())
	}
	if strings.Contains(m.Status()["diagnostics"].(string), "trycloudflare") {
		t.Fatal("diagnostics must redact URL")
	}
	m.Stop()
	if m.Status()["state"] != "stopped" || m.PublicURL() != "" {
		t.Fatal("stop must clear state/url")
	}
}

func TestFakeTunnelFailureAndUnreachable(t *testing.T) {
	stubVerify(t, true)
	bin := fakeBinary(t, `echo "failed to connect" >&2; exit 1`)
	overrideFinder(t, func(string) string { return bin })
	m := New(t.TempDir(), 47891)
	if err := m.Start(false); err != nil {
		t.Fatal(err)
	}
	waitForState(t, m, "failed")

	// URL printed but health check fails => failed, never ready.
	stubVerify(t, false)
	bin2 := fakeBinary(t, `echo "https://brave-otter-1234.trycloudflare.com" >&2; sleep 5`)
	overrideFinder(t, func(string) string { return bin2 })
	m2 := New(t.TempDir(), 47891)
	if err := m2.Start(false); err != nil {
		t.Fatal(err)
	}
	waitForState(t, m2, "failed")
	m2.Stop()
}

func TestFakeTunnelTimeout(t *testing.T) {
	stubVerify(t, true)
	orig := connectTimeout
	connectTimeout = 300 * time.Millisecond
	t.Cleanup(func() { connectTimeout = orig })
	bin := fakeBinary(t, `sleep 5`)
	overrideFinder(t, func(string) string { return bin })
	m := New(t.TempDir(), 47891)
	if err := m.Start(false); err != nil {
		t.Fatal(err)
	}
	waitForState(t, m, "failed")
}

func TestNeedsDownloadAndPlantedBinaryRefused(t *testing.T) {
	stubVerify(t, true)
	overrideFinder(t, func(string) string { return "" })
	m := New(t.TempDir(), 47891)
	if err := m.Start(false); err != ErrNeedsDownload {
		t.Fatalf("want ErrNeedsDownload, got %v", err)
	}
	if m.Status()["state"] != "needs_download" {
		t.Fatalf("state %v", m.Status())
	}

	// Planted unverified binary in tools dir: refused + removed,
	// surfaces needs_download without consent, never executed.
	dir := t.TempDir()
	tools := filepath.Join(dir, "tools")
	_ = os.MkdirAll(tools, 0o755)
	planted := filepath.Join(tools, binaryName)
	_ = os.WriteFile(planted, []byte("#!/bin/sh\necho pwned\n"), 0o755)
	overrideFinder(t, func(string) string { return planted })
	m2 := New(dir, 47891)
	if err := m2.Start(false); err != nil {
		t.Fatal(err) // async: connecting first
	}
	waitForState(t, m2, "needs_download")
	if _, err := os.Stat(planted); !os.IsNotExist(err) {
		t.Fatal("planted binary must be removed")
	}
}

func TestExtractExcludesAPIHost(t *testing.T) {
	if u := extractTunnelURL("POST https://api.trycloudflare.com/tunnel"); u != "" {
		t.Fatalf("api host must be excluded, got %q", u)
	}
}
