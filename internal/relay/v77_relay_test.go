package relay

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// --- (1) WS binary frames, fragmentation, ping/pong ---

func wsPipePair() (client, server *wsConn) {
	c1, c2 := net.Pipe()
	return &wsConn{c: c1, r: bufio.NewReader(c1), client: true},
		&wsConn{c: c2, r: bufio.NewReader(c2)}
}

func TestV77BinaryFrameRoundtrip(t *testing.T) {
	client, server := wsPipePair()
	defer client.c.Close()
	defer server.c.Close()

	payload := make([]byte, 70000) // >64KiB: 127-length form too
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	go func() { _ = client.WriteBinary(payload) }()
	op, got, err := server.ReadMessage()
	if err != nil || op != opBinary || !bytes.Equal(got, payload) {
		t.Fatalf("binary roundtrip op=%d len=%d err=%v", op, len(got), err)
	}

	// Fragmented binary message with an interleaved ping: the ping
	// must be answered (pong) without breaking reassembly, and the
	// following text message must still parse (ReadText compat).
	go func() {
		_ = client.writeFrameFin(opBinary, []byte("hello-"), false)
		_ = client.WritePing([]byte("hb"))
		_ = client.writeFrameFin(opContinuation, []byte("frag"), false)
		_ = client.writeFrameFin(opContinuation, []byte("mented"), true)
		_ = client.WriteText([]byte("after"))
	}()
	// Read the pong raw off the client side while the server reads.
	pongCh := make(chan []byte, 1)
	go func() {
		// Server->client frames are unmasked; parse one frame.
		h := make([]byte, 2)
		if _, err := io.ReadFull(client.r, h); err != nil {
			pongCh <- nil
			return
		}
		if h[0]&0x0f != opPong {
			pongCh <- nil
			return
		}
		b := make([]byte, int(h[1]&0x7f))
		_, _ = io.ReadFull(client.r, b)
		pongCh <- b
	}()
	op, got, err = server.ReadMessage()
	if err != nil || op != opBinary || string(got) != "hello-fragmented" {
		t.Fatalf("fragmented reassembly op=%d %q err=%v", op, got, err)
	}
	if pong := <-pongCh; string(pong) != "hb" {
		t.Fatalf("ping not answered with pong payload, got %q", pong)
	}
	if got, err := server.ReadText(); err != nil || string(got) != "after" {
		t.Fatalf("ReadText after fragments: %q %v", got, err)
	}
	// ReadText compat: binary payload is returned as before.
	go func() { _ = client.WriteBinary([]byte{0, 1, 2}) }()
	if got, err := server.ReadText(); err != nil || !bytes.Equal(got, []byte{0, 1, 2}) {
		t.Fatalf("ReadText binary compat: %v %v", got, err)
	}
}

func TestV77FragmentedMessageTotalCap(t *testing.T) {
	client, server := wsPipePair()
	defer client.c.Close()
	defer server.c.Close()
	chunk := make([]byte, 4<<20)
	go func() {
		_ = client.writeFrameFin(opBinary, chunk, false)
		_ = client.writeFrameFin(opContinuation, chunk, false)
		_ = client.writeFrameFin(opContinuation, []byte("x"), true)
	}()
	if _, _, err := server.ReadMessage(); err == nil ||
		!strings.Contains(err.Error(), "message too large") {
		t.Fatalf("over-cap fragmented message err=%v", err)
	}

	client2, server2 := wsPipePair()
	defer client2.c.Close()
	defer server2.c.Close()
	go func() { _ = client2.writeFrameFin(opContinuation, []byte("orphan"), true) }()
	if _, _, err := server2.ReadMessage(); err == nil ||
		!strings.Contains(err.Error(), "continuation without start") {
		t.Fatalf("orphan continuation err=%v", err)
	}
}

// --- (2) envelope v2 splitting ---

func TestV77SplitResponseParts(t *testing.T) {
	if envs := splitResponse(Envelope{ID: "a", Status: 200, Body: strings.Repeat("x", partThresholdBytes)}); len(envs) != 1 || envs[0].Kind != envelopeKindResponse {
		t.Fatalf("at-threshold must stay single: %+v", envs)
	}
	// Multibyte runes straddling slice boundaries must survive.
	body := strings.Repeat("observe-স্ক্রিন-📸-", 6000) // ~150KB
	envs := splitResponse(Envelope{ID: "a", Status: 200, Body: body})
	if len(envs) < 2 {
		t.Fatalf("large body not parted: %d envelopes", len(envs))
	}
	var joined strings.Builder
	for i, env := range envs {
		if env.Kind != envelopeKindPart || env.Part != i+1 || env.Parts != len(envs) ||
			env.FrameID == "" || env.FrameID != envs[0].FrameID {
			t.Fatalf("part %d header wrong: %+v", i, env)
		}
		if len(env.Body) > partSliceBytes {
			t.Fatalf("part %d body %d > slice cap", i, len(env.Body))
		}
		if env.SHA256 != sha256Hex([]byte(body)) ||
			env.PartSHA256 != sha256Hex([]byte(env.Body)) {
			t.Fatalf("part %d hashes wrong", i)
		}
		if reason := validatePart(env); reason != "" {
			t.Fatalf("part %d invalid: %s", i, reason)
		}
		joined.WriteString(env.Body)
	}
	if joined.String() != body {
		t.Fatal("joined parts != original body")
	}
}

// queueOneMCP starts a /mcp request against a fresh relay server
// with no Orbital WS connected (so it long-poll queues), drains the
// queued envelope via /poll, and returns everything a part test
// needs. The /mcp result arrives on mcpDone.
func queueOneMCP(t *testing.T, token string) (srvURL, room, secret string, env Envelope, mcpDone chan struct {
	code int
	body string
}) {
	t.Helper()
	srv := NewServer()
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	room, secret = RoomFor(token), RelaySecret(token)
	mcpDone = make(chan struct {
		code int
		body string
	}, 1)
	go func() {
		req, _ := http.NewRequest("POST", ts.URL+"/mcp?room="+room, strings.NewReader(`{"jsonrpc":"2.0"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			mcpDone <- struct {
				code int
				body string
			}{-1, err.Error()}
			return
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		mcpDone <- struct {
			code int
			body string
		}{resp.StatusCode, string(b)}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		srv.mu.Lock()
		queued := len(srv.queued[room])
		srv.mu.Unlock()
		if queued == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("mcp request never queued")
		}
		time.Sleep(10 * time.Millisecond)
	}
	req, _ := http.NewRequest("GET", ts.URL+"/poll?room="+room, nil)
	req.Header.Set("X-Orbital-Relay-Secret", secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || json.Unmarshal(b, &env) != nil || env.ID == "" {
		t.Fatalf("poll drain %d %s", resp.StatusCode, b)
	}
	return ts.URL, room, secret, env, mcpDone
}

func respondEnv(t *testing.T, srvURL, room, secret string, env Envelope) (int, Envelope) {
	t.Helper()
	ob, _ := json.Marshal(env)
	req, _ := http.NewRequest("POST", srvURL+"/respond?room="+room, bytes.NewReader(ob))
	req.Header.Set("X-Orbital-Relay-Secret", secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var ack Envelope
	_ = json.Unmarshal(b, &ack)
	return resp.StatusCode, ack
}

func TestV77PartReassemblyCorruptAndMissing(t *testing.T) {
	large := strings.Repeat("PARTIAL-SECRET-", 4000) // 60KB, 4 parts

	t.Run("corrupt slice hash", func(t *testing.T) {
		url, room, secret, env, done := queueOneMCP(t, "tok-corrupt")
		parts := splitResponse(Envelope{ID: env.ID, Status: 200, Body: large})
		parts[0].Body = "tampered" + parts[0].Body[8:]
		code, ack := respondEnv(t, url, room, secret, parts[0])
		if code != 502 || ack.Kind != envelopeKindAck || ack.Status != 502 {
			t.Fatalf("corrupt part respond = %d %+v, want 502 ack", code, ack)
		}
		res := <-done
		if res.code != 502 || !strings.Contains(res.body, "reassembly failed") ||
			strings.Contains(res.body, "PARTIAL-SECRET") {
			t.Fatalf("mcp = %d %q, want explicit 502, no partial body", res.code, res.body)
		}
	})

	t.Run("missing middle part", func(t *testing.T) {
		url, room, secret, env, done := queueOneMCP(t, "tok-missing")
		parts := splitResponse(Envelope{ID: env.ID, Status: 200, Body: large})
		if code, ack := respondEnv(t, url, room, secret, parts[0]); code != 202 || ack.Status != 202 {
			t.Fatalf("part1 respond = %d %+v, want 202 ack", code, ack)
		}
		// Final part arrives with parts 2..n-1 missing.
		code, ack := respondEnv(t, url, room, secret, parts[len(parts)-1])
		if code != 502 || ack.Status != 502 {
			t.Fatalf("final-with-gap respond = %d %+v, want 502 ack", code, ack)
		}
		res := <-done
		if res.code != 502 || !strings.Contains(res.body, "missing part") ||
			strings.Contains(res.body, "PARTIAL-SECRET") {
			t.Fatalf("mcp = %d %q, want explicit 502 missing, no partial", res.code, res.body)
		}
	})

	t.Run("whole-body hash mismatch", func(t *testing.T) {
		url, room, secret, env, done := queueOneMCP(t, "tok-whole")
		parts := splitResponse(Envelope{ID: env.ID, Status: 200, Body: large})
		for i := range parts {
			parts[i].SHA256 = sha256Hex([]byte("some other body"))
		}
		var code int
		var ack Envelope
		for _, p := range parts {
			code, ack = respondEnv(t, url, room, secret, p)
		}
		if code != 502 || ack.Status != 502 {
			t.Fatalf("whole-hash respond = %d %+v, want 502 ack", code, ack)
		}
		res := <-done
		if res.code != 502 || strings.Contains(res.body, "PARTIAL-SECRET") {
			t.Fatalf("mcp = %d %q, want 502, no partial body", res.code, res.body)
		}
	})

	t.Run("missing part assembly timeout", func(t *testing.T) {
		old := partAssemblyTimeout
		partAssemblyTimeout = 250 * time.Millisecond
		defer func() { partAssemblyTimeout = old }()
		url, room, secret, env, done := queueOneMCP(t, "tok-timeout")
		parts := splitResponse(Envelope{ID: env.ID, Status: 200, Body: large})
		if code, _ := respondEnv(t, url, room, secret, parts[0]); code != 202 {
			t.Fatalf("part1 respond = %d, want 202", code)
		}
		select {
		case res := <-done:
			if res.code != 502 || !strings.Contains(res.body, "missing part") {
				t.Fatalf("mcp after assembly timeout = %d %q, want 502 missing", res.code, res.body)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("assembly timeout never answered the pending request")
		}
	})
}

// Large response end-to-end through the Go relay server (WS path),
// intact by hash; the handler also honours orbital_verify padBytes
// so verifiedObserve must come up true (its 32KiB echo is itself a
// parted response).
func TestV77LargeResponseThroughRelayIntact(t *testing.T) {
	srv := httptest.NewServer(NewServer().Handler())
	defer srv.Close()
	large := strings.Repeat("aGVsbG8td29ybGQtdGhpcy1pcy1hLXNjcmVlbnNob3Qt", 6000) // ~264KB
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "orbital_verify") {
			var req struct {
				Params struct {
					Arguments struct {
						Nonce    string `json:"nonce"`
						PadBytes int    `json:"padBytes"`
					} `json:"arguments"`
				} `json:"params"`
			}
			_ = json.Unmarshal(b, &req)
			pad := ""
			if req.Params.Arguments.PadBytes > 0 {
				pad = strings.Repeat("p", req.Params.Arguments.PadBytes)
			}
			fmt.Fprintf(w, `{"nonce":%q,"pad":%q}`, req.Params.Arguments.Nonce, pad)
			return
		}
		_, _ = w.Write([]byte(large))
	})
	c := NewClient()
	c.Start(srv.URL, "tok-large", handler)
	defer c.Stop()
	deadline := time.Now().Add(30 * time.Second)
	for c.Endpoint() == "" && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if c.Endpoint() == "" {
		t.Fatalf("relay never ready: %v", c.Status(true))
	}
	st := c.Status(true)
	if st["verifiedPing"] != true || st["verifiedObserve"] != true {
		t.Fatalf("verify flags ping=%v observe=%v, want both true", st["verifiedPing"], st["verifiedObserve"])
	}
	req, _ := http.NewRequest("POST", c.Endpoint(), strings.NewReader(`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"desktop_observe"}}`))
	req.Header.Set("Authorization", "Bearer tok-large")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(b) != large ||
		sha256Hex(b) != sha256Hex([]byte(large)) {
		t.Fatalf("large round trip code=%d len=%d hashMatch=%v",
			resp.StatusCode, len(b), sha256Hex(b) == sha256Hex([]byte(large)))
	}
}

// (3) MCP side without pad support: ready on the nonce ping alone,
// verifiedObserve=false.
func TestV77VerifyObserveTolerantFallback(t *testing.T) {
	srv := httptest.NewServer(NewServer().Handler())
	defer srv.Close()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body) // echo: nonce present, never padded
		_, _ = w.Write([]byte("echo:" + string(b)))
	})
	c := NewClient()
	c.Start(srv.URL, "tok-nopad", handler)
	defer c.Stop()
	deadline := time.Now().Add(30 * time.Second)
	for c.Endpoint() == "" && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if c.Endpoint() == "" {
		t.Fatalf("relay never ready without pad support: %v", c.Status(true))
	}
	st := c.Status(true)
	if st["verified"] != true || st["verifiedPing"] != true || st["verifiedObserve"] != false {
		t.Fatalf("verify flags verified=%v ping=%v observe=%v, want true/true/false",
			st["verified"], st["verifiedPing"], st["verifiedObserve"])
	}
}

// Parted response over binary WS frames + final ack, raw client.
func TestV77BinaryPartEnvelopesThroughServer(t *testing.T) {
	srv := httptest.NewServer(NewServer().Handler())
	defer srv.Close()
	token := "tok-binary-parts"
	room := RoomFor(token)
	ws, err := dialWS(srv.URL, room, RelaySecret(token))
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	type result struct {
		code int
		body string
	}
	done := make(chan result, 1)
	go func() {
		req, _ := http.NewRequest("POST", srv.URL+"/mcp?room="+room, strings.NewReader(`{"jsonrpc":"2.0"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			done <- result{-1, err.Error()}
			return
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		done <- result{resp.StatusCode, string(b)}
	}()
	_, msg, err := ws.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	var reqEnv Envelope
	if json.Unmarshal(msg, &reqEnv) != nil || reqEnv.ID == "" {
		t.Fatalf("bad request envelope %s", msg)
	}
	large := strings.Repeat("binary-frame-body-", 5000) // 90KB
	parts := splitResponse(Envelope{ID: reqEnv.ID, Status: 200, Body: large})
	for _, p := range parts {
		b, _ := json.Marshal(p)
		if err := ws.WriteBinary(b); err != nil {
			t.Fatal(err)
		}
	}
	// Final ack must come back over the WS.
	_ = ws.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, msg, err = ws.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	var ack Envelope
	if json.Unmarshal(msg, &ack) != nil || ack.Kind != envelopeKindAck ||
		ack.Status != 200 || ack.FrameID != parts[0].FrameID {
		t.Fatalf("final ack = %s", msg)
	}
	res := <-done
	if res.code != 200 || res.body != large || sha256Hex([]byte(res.body)) != sha256Hex([]byte(large)) {
		t.Fatalf("mcp large binary-parts code=%d len=%d", res.code, len(res.body))
	}
}

// Long-poll path: same part envelopes via /respond, final ack
// required by the client sender.
func TestV77LongPollPartedResponseAndAckExpectation(t *testing.T) {
	url, room, secret, env, done := queueOneMCP(t, "tok-poll-parts")
	_ = secret
	large := strings.Repeat("longpoll-body-", 6000) // 84KB
	c := NewClient()
	err := c.sendPollResponse(context.Background(), http.DefaultClient, url, room, "tok-poll-parts",
		Envelope{ID: env.ID, Status: 200, Body: large})
	if err != nil {
		t.Fatalf("sendPollResponse: %v", err)
	}
	res := <-done
	if res.code != 200 || res.body != large {
		t.Fatalf("mcp long-poll parts code=%d len=%d", res.code, len(res.body))
	}

	// A relay that never acks the final part (v1 204 behaviour)
	// must surface as an explicit client error, not silent success.
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer stub.Close()
	err = c.sendPollResponse(context.Background(), http.DefaultClient, stub.URL, room, "tok-poll-parts",
		Envelope{ID: "x", Status: 200, Body: large})
	if err == nil || !strings.Contains(err.Error(), "final ack") {
		t.Fatalf("missing final ack err=%v", err)
	}
}

// (4) reconnect jitter bounds + backoff growth/cap.
func TestV77BackoffJitter(t *testing.T) {
	if d := jitterDelay(10*time.Second, 0); d != 5*time.Second {
		t.Fatalf("jitter frac0 = %v, want 5s", d)
	}
	if d := jitterDelay(10*time.Second, 1); d != 10*time.Second {
		t.Fatalf("jitter frac1 = %v, want 10s", d)
	}
	if d := jitterDelay(10*time.Second, 0.5); d != 7500*time.Millisecond {
		t.Fatalf("jitter frac.5 = %v, want 7.5s", d)
	}
	if d := jitterDelay(time.Second, 99); d != time.Second {
		t.Fatalf("jitter clamp = %v, want 1s", d)
	}
	if nextBackoff(time.Second) != 2*time.Second ||
		nextBackoff(30*time.Second) != 30*time.Second {
		t.Fatal("backoff growth/cap wrong")
	}
}
