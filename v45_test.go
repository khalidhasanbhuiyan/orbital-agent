package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Simulate a request arriving through the Cloudflare tunnel: foreign
// Host, no cookie/Origin. /healthz + /orbital-ping must answer the
// marker; everything else stays forbidden.
func TestHealthzViaTunnelHost(t *testing.T) {
	_, h := testApp(t)

	for _, path := range []string{"/healthz", "/orbital-ping"} {
		req := httptest.NewRequest("GET", "https://brave-otter-1234.trycloudflare.com"+path, nil)
		req.Host = "brave-otter-1234.trycloudflare.com"
		req.RemoteAddr = "198.41.192.167:443"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "orbital-ok") {
			t.Fatalf("%s via tunnel host: %d %q", path, rec.Code, rec.Body.String())
		}
	}
	req := httptest.NewRequest("GET", "https://brave-otter-1234.trycloudflare.com/api/bootstrap", nil)
	req.Host = "brave-otter-1234.trycloudflare.com"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("api via tunnel host must stay forbidden, got %d", rec.Code)
	}
}

func TestPingRateLimited(t *testing.T) {
	a, _ := testApp(t)
	req := httptest.NewRequest("GET", "http://x/healthz", nil)
	req.RemoteAddr = "203.0.113.9:1234"
	for i := 0; i < 120; i++ {
		if !a.pingAllowed(req) {
			t.Fatalf("blocked early at %d", i)
		}
	}
	if a.pingAllowed(req) {
		t.Fatal("121st ping in a minute must be rate limited")
	}
}
