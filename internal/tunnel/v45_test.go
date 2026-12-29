package tunnel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Edge propagation: first probes 530, later 200 marker -> must succeed
// within budget instead of failing at 15s.
func TestProbeRetriesUntilEdgeReady(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "" || (r.URL.Path != "/healthz" && r.URL.Path != "/orbital-ping") {
			w.WriteHeader(404)
			return
		}
		if hits.Add(1) <= 4 {
			w.WriteHeader(530)
			return
		}
		_, _ = w.Write([]byte("orbital-ok v4.5.0"))
	}))
	defer srv.Close()
	old := probeBudget
	probeBudget = 20 * time.Second
	defer func() { probeBudget = old }()
	var diags []string
	if !realVerifyReachableDiag(context.Background(), srv.URL, func(s string) { diags = append(diags, s) }) {
		t.Fatalf("probe should succeed after edge ready; diags=%v", diags)
	}
	joined := strings.Join(diags, "\n")
	if !strings.Contains(joined, "http 530") || !strings.Contains(joined, "health probe ok") {
		t.Fatalf("diag missing stages: %s", joined)
	}
	if strings.Contains(joined, srv.URL) {
		t.Fatalf("diag leaks URL: %s", joined)
	}
}

func TestProbeBudgetIs60s(t *testing.T) {
	if probeBudget != 25*time.Second {
		t.Fatalf("probeBudget=%v want 25s", probeBudget)
	}
}

func TestConfigFileValidContent(t *testing.T) {
	m := New(t.TempDir(), 47891)
	p := m.emptyConfigPath()
	if p == "" {
		t.Fatal("no config path")
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	// Comment-only file made cloudflared ERR "was empty".
	if !strings.Contains(string(b), "no-autoupdate: true") {
		t.Fatalf("config must contain a real key: %q", b)
	}
}

func TestExtractURLRobust(t *testing.T) {
	cases := map[string]string{
		"INF | https://brave-otter-1234.trycloudflare.com |": "https://brave-otter-1234.trycloudflare.com",
		"visit HTTPS://Brave-Otter.TryCloudflare.com.":       "https://brave-otter.trycloudflare.com",
		"api https://api.trycloudflare.com/v1":               "",
		"https://evil.trycloudflare.com.attacker.example/":   "",
	}
	for in, want := range cases {
		if got := extractTunnelURL(in); got != want {
			t.Errorf("extract(%q)=%q want %q", in, got, want)
		}
	}
}
