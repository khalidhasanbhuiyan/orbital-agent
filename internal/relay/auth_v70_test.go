package relay

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// room id alone must not authorize Orbital-side
// endpoints, and queued envelopes (which carry the Bearer token)
// must not be drainable without the room secret.
func TestRelayOrbitalEndpointsRequireSecret(t *testing.T) {
	srv := httptest.NewServer(NewServer().Handler())
	defer srv.Close()
	token := "pairing-token-for-test"
	room := RoomFor(token)
	secret := RelaySecret(token)
	if secret == room || len(secret) != 64 || RelaySecret(token) != secret ||
		RelaySecret("other-token") == secret {
		t.Fatal("relay secret must be deterministic, token-bound, != room")
	}

	// Queue one envelope via an authenticated /mcp POST (no Orbital
	// connected, so it long-poll queues and waits for /respond).
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mcpDone := make(chan int, 1)
	go func() {
		req, _ := http.NewRequestWithContext(ctx, "POST",
			srv.URL+"/mcp?room="+room, strings.NewReader(`{"jsonrpc":"2.0"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			mcpDone <- -1
			return
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		mcpDone <- resp.StatusCode
	}()
	time.Sleep(300 * time.Millisecond) // let it queue + bind verifier

	get := func(path, secretHdr string) (int, []byte) {
		req, _ := http.NewRequest("GET", srv.URL+path, nil)
		if secretHdr != "" {
			req.Header.Set("X-Orbital-Relay-Secret", secretHdr)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}
	// No secret and wrong secret: 401, envelope not drained.
	if code, b := get("/poll?room="+room, ""); code != 401 || strings.Contains(string(b), token) {
		t.Fatalf("unauth poll = %d %s", code, b)
	}
	wrong := strings.Repeat("a", 64)
	if code, b := get("/poll?room="+room, wrong); code != 401 || strings.Contains(string(b), token) {
		t.Fatalf("wrong-secret poll = %d %s", code, b)
	}
	// /orbital WS without/with wrong secret: 401 before upgrade.
	for _, s := range []string{"", wrong} {
		req, _ := http.NewRequest("GET", srv.URL+"/orbital?room="+room, nil)
		req.Header.Set("X-Orbital-Room", room)
		req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
		if s != "" {
			req.Header.Set("X-Orbital-Relay-Secret", s)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Fatalf("orbital secret %q = %d, want 401", s, resp.StatusCode)
		}
	}
	// Correct secret drains exactly the queued envelope.
	code, b := get("/poll?room="+room, secret)
	if code != 200 {
		t.Fatalf("auth poll = %d %s", code, b)
	}
	var env Envelope
	if json.Unmarshal(b, &env) != nil || env.ID == "" {
		t.Fatalf("bad envelope %s", b)
	}
	// /respond: wrong secret rejected, correct secret completes /mcp.
	respond := func(secretHdr string) int {
		body, _ := json.Marshal(Envelope{ID: env.ID, Status: 200, Body: `{"ok":true}`})
		req, _ := http.NewRequest("POST", srv.URL+"/respond?room="+room, strings.NewReader(string(body)))
		req.Header.Set("X-Orbital-Relay-Secret", secretHdr)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := respond(wrong); code != 401 {
		t.Fatalf("wrong-secret respond = %d, want 401", code)
	}
	if code := respond(secret); code != 204 {
		t.Fatalf("auth respond = %d, want 204", code)
	}
	select {
	case code := <-mcpDone:
		if code != 200 {
			t.Fatalf("mcp completed with %d, want 200", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("mcp did not complete after respond")
	}
}

// A hijacker who binds the room first must not receive the envelope:
// the first real /mcp detects the verifier mismatch and refuses.
func TestRelayHijackBindingRefusedAtMCP(t *testing.T) {
	srv := httptest.NewServer(NewServer().Handler())
	defer srv.Close()
	token := "pairing-token-hijack-test"
	room := RoomFor(token)
	attacker := strings.Repeat("b", 64)
	ws, err := dialWS(srv.URL, room, attacker) // binds attacker verifier
	if err != nil {
		t.Fatalf("attacker bind dial: %v", err)
	}
	defer ws.Close()
	// Real Orbital is locked out while the attacker binding stands.
	if _, err := dialWS(srv.URL, room, RelaySecret(token)); err == nil {
		t.Fatal("orbital dial must fail against attacker binding")
	}
	req, _ := http.NewRequest("POST", srv.URL+"/mcp?room="+room, strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 502 || strings.Contains(string(b), token) {
		t.Fatalf("mcp vs hijack binding = %d %s, want 502 no token", resp.StatusCode, b)
	}
	// Binding was dropped: real Orbital can connect now.
	ws2, err := dialWS(srv.URL, room, RelaySecret(token))
	if err != nil {
		t.Fatalf("orbital dial after mismatch clear: %v", err)
	}
	ws2.Close()
}

// Fixed operator secret mode: exact secret required, no binding.
func TestRelayFixedSecretMode(t *testing.T) {
	srv := httptest.NewServer(NewServerWithSecret("operator-secret-0123456789").Handler())
	defer srv.Close()
	room := RoomFor("some-token")
	respond := func(secretHdr string) int {
		req, _ := http.NewRequest("POST", srv.URL+"/respond?room="+room,
			strings.NewReader(`{"id":"x","body":"{}"}`))
		if secretHdr != "" {
			req.Header.Set("X-Orbital-Relay-Secret", secretHdr)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := respond(""); code != 401 {
		t.Fatalf("no secret = %d, want 401", code)
	}
	if code := respond(strings.Repeat("c", 64)); code != 401 {
		t.Fatalf("derived-style secret in fixed mode = %d, want 401", code)
	}
	if code := respond("operator-secret-0123456789"); code != 204 {
		t.Fatalf("operator secret = %d, want 204", code)
	}
}
