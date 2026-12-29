package tunnel

import (
	"strings"
	"testing"
	"time"
)

func TestParserBannerVariants(t *testing.T) {
	cases := []struct{ provider, line, want string }{
		{"pinggy", "You can access local server via following URL(s): https://abc-123.a.free.pinggy.link", "https://abc-123.a.free.pinggy.link"},
		{"pinggy", "\x1b[32mhttps://xyz.free.pinggy.link\x1b[0m  domain-rotate enabled", "https://xyz.free.pinggy.link"},
		{"pinggy", "http://q1.a.free.pinggy.link:443/", "https://q1.a.free.pinggy.link"},
		{"localhostrun", "tunneled with tls termination, https://a1b2.lhr.life", "https://a1b2.lhr.life"},
		{"localhostrun", "https://x9.localhost.run", "https://x9.localhost.run"},
		{"localhostrun", "https://evil.lhr.life.attacker.example", ""},
		{"pinggy", "https://x.pinggy.link.evil.example", ""},
	}
	for _, c := range cases {
		if got := extractProviderURL(c.provider, c.line); got != c.want {
			t.Errorf("%s %q = %q want %q", c.provider, c.line, got, c.want)
		}
	}
}

func TestAttemptsNotResetOnFailure(t *testing.T) {
	m := New(t.TempDir(), 1234)
	m.generation = 1
	start := time.Now().Add(-25 * time.Second)
	m.recordAttempt(1, AttemptDiag{Provider: "pinggy", Protocol: "ssh", TimeoutSec: 25, Outcome: "running"})
	m.recordAttempt(1, AttemptDiag{Provider: "localhostrun", Protocol: "ssh", TimeoutSec: 25, Outcome: "running"})
	m.finishAttempt(1, "pinggy", "failed", "timed out waiting for tunnel address", start)
	m.finishAttempt(1, "localhostrun", "failed", "timed out waiting for tunnel address", start)
	st := m.Status()
	if st["attempt"] != 2 {
		t.Fatalf("attempt=%v want 2 (never reset to 0 hiding tries)", st["attempt"])
	}
	if st["provider"] == "" || st["provider"] == "-" {
		t.Fatalf("provider hidden: %v", st["provider"])
	}
	sum := m.attemptsSummary()
	if !strings.Contains(sum, "pinggy") || !strings.Contains(sum, "limit 25s") {
		t.Fatalf("summary=%q", sum)
	}
	if strings.Contains(sum, "all methods") {
		t.Fatal("vague all-methods claim")
	}
}
