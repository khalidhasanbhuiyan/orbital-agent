package tunnel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRateLimitedDetection(t *testing.T) {
	for _, line := range []string{
		"ERR failed to provision quick tunnel status 429",
		"error code 429 too many requests",
		"Rate limit exceeded",
	} {
		if !isRateLimitedLine(line) {
			t.Errorf("should detect 429: %q", line)
		}
	}
	if isRateLimitedLine("Registered tunnel connection protocol=quic") {
		t.Error("false 429 positive")
	}
}

func TestProviderURLExtract(t *testing.T) {
	cases := map[string]struct{ provider, want string }{
		"tunneled with tls termination, https://abc123.lhr.life":          {"localhostrun", "https://abc123.lhr.life"},
		"https://xyz-1-2-3-4.a.free.pinggy.link":                          {"pinggy", "https://xyz-1-2-3-4.a.free.pinggy.link"},
		"Forwarding HTTP traffic from https://a1b2.serveousercontent.com": {"serveo", "https://a1b2.serveousercontent.com"},
		"https://abc.lhr.life.evil.example/":                              {"localhostrun", ""},
		"https://abc.trycloudflare.com":                                   {"localhostrun", ""},
	}
	for line, c := range cases {
		if got := extractProviderURL(c.provider, line); got != c.want {
			t.Errorf("extract %s %q = %q want %q", c.provider, line, got, c.want)
		}
	}
}

// 429 from cloudflared must stop cloudflare retries and switch to SSH fallback.
func Test429SwitchesProvider(t *testing.T) {
	stubVerify(t, true)
	dir := t.TempDir()
	cf := filepath.Join(dir, "cloudflared")
	_ = os.WriteFile(cf, []byte("#!/bin/sh\necho 'ERR provisioning failed status 429 rate limit' >&2\nsleep 5\n"), 0o755)
	ssh := filepath.Join(dir, "ssh")
	_ = os.WriteFile(ssh, []byte("#!/bin/sh\necho 'https://abc123.lhr.life'\nsleep 5\n"), 0o755)
	overrideFinder(t, func(string) string { return cf })
	origSSH := findSSH
	findSSH = func() string { return ssh }
	t.Cleanup(func() { findSSH = origSSH })
	m := New(t.TempDir(), 47891)
	if err := m.Start(false); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	waitForState(t, m, "ready")
	if m.PublicURL() != "https://abc123.lhr.life" {
		t.Fatalf("fallback url %q", m.PublicURL())
	}
	st := m.Status()
	if st["provider"] != "localhostrun" {
		t.Fatalf("provider %v", st["provider"])
	}
	joined := strings.Join(st["diagLog"].([]string), "\n")
	// v4.8: SSH ladder runs before Cloudflare, so 429 is avoided entirely.
	if !strings.Contains(joined, "provider=pinggy") {
		t.Fatalf("diag missing ssh-first ladder: %s", joined)
	}
	if strings.Contains(joined, "lhr.life") {
		t.Fatal("diag leaks tunnel URL")
	}
}
