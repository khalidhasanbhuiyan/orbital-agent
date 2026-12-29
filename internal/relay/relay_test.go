package relay

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Full simulation: relay server + Orbital outbound client + Muse POST.
func TestRelayRoundTripSimulation(t *testing.T) {
	srv := httptest.NewServer(NewServer().Handler())
	defer srv.Close()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Header.Get("Authorization") != "Bearer tok123" {
			w.WriteHeader(401)
			_, _ = w.Write([]byte("bad auth"))
			return
		}
		_, _ = w.Write([]byte("orbital-ok echo:" + string(b)))
	})
	c := NewClient()
	c.Start(srv.URL, "tok123", handler)
	defer c.Stop()
	deadline := time.Now().Add(10 * time.Second)
	for c.Endpoint() == "" && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	ep := c.Endpoint()
	if ep == "" {
		t.Fatalf("relay never ready: %v", c.Status(true))
	}
	if !c.Status(true)["verified"].(bool) {
		t.Fatal("nonce verify not done")
	}
	// Muse side: POST MCP through relay.
	req, _ := http.NewRequest("POST", ep, strings.NewReader(`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"desktop_ping"}}`))
	req.Header.Set("Authorization", "Bearer tok123")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(b), "orbital-ok") {
		t.Fatalf("round trip %d %s", resp.StatusCode, b)
	}
	// Wrong token rejected by relay room check.
	req2, _ := http.NewRequest("POST", ep, strings.NewReader(`{}`))
	req2.Header.Set("Authorization", "Bearer wrong")
	resp2, _ := http.DefaultClient.Do(req2)
	if resp2.StatusCode != 401 {
		t.Fatalf("wrong token status %d", resp2.StatusCode)
	}
	resp2.Body.Close()
	lights := c.Status(true)["lights"].(map[string]any)
	if lights["local"] != "on" || lights["relay"] != "on" || lights["muse"] != "connected" {
		t.Fatalf("lights %v", lights)
	}
}

func TestRelayNotConfiguredHonest(t *testing.T) {
	c := NewClient()
	c.Start("", "tok", http.NotFoundHandler())
	if c.Status(true)["relayState"] != "not_configured" || c.Endpoint() != "" {
		t.Fatalf("honest not_configured expected: %v", c.Status(true))
	}
}
