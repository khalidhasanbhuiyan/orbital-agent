package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"orbital-agent/internal/config"
	"orbital-agent/internal/muse"
	"orbital-agent/internal/security"
	"orbital-agent/internal/tunnel"
)

// v7.7 connect honesty: permanent relay URL + Ready only after
// external ping+observe verification through the public endpoint.

func v77Post(t *testing.T, h http.Handler, cookie, csrf, path, body string) map[string]any {
	t.Helper()
	req := httptest.NewRequest("POST", "http://127.0.0.1:47891"+path, strings.NewReader(body))
	req.Host = "127.0.0.1:47891"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Orbital-CSRF", csrf)
	req.AddCookie(&http.Cookie{Name: security.CookieName, Value: cookie})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s: %v %s", path, err, rec.Body.String())
	}
	return out
}

// v77FakeEndpoint is a fake public MCP endpoint: desktop_ping ok,
// desktop_observe either a complete image response or a truncated
// (incomplete JSON) body, per mode.
type v77FakeEndpoint struct {
	mu       sync.Mutex
	mode     string // ok|truncated
	token    func() string
	pings    int
	observes int
	authBad  int
	maxWidth float64
	marker   bool
}

func (f *v77FakeEndpoint) handler(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		} `json:"params"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	f.mu.Lock()
	if r.Header.Get("Authorization") != "Bearer "+f.token() {
		f.authBad++
	}
	if req.Params.Arguments["orbital_verify"] == true {
		f.marker = true
	}
	mode := f.mode
	switch req.Params.Name {
	case "desktop_ping":
		f.pings++
	case "desktop_observe", "capture_screen_chunk":
		f.observes++
		f.maxWidth, _ = req.Params.Arguments["maxWidth"].(float64)
	}
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch req.Params.Name {
	case "desktop_ping":
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"x","result":{"content":[{"type":"text","text":"orbital-ok v7.7.0"}]}}`))
	case "desktop_observe", "capture_screen_chunk":
		if mode == "truncated" {
			// Cut mid-image: incomplete JSON, as a truncating
			// tunnel/relay delivers it.
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"x","result":{"content":[{"type":"image","data":"/9j/2Q`))
			return
		}
		img := base64.StdEncoding.EncodeToString(
			append([]byte{0xff, 0xd8, 0xff, 0xe0}, make([]byte, 256)...))
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "x",
			"result": map[string]any{"content": []map[string]any{
				{"type": "text", "text": "frameId=f1\ndata=abc"},
				{"type": "image", "data": img, "mimeType": "image/jpeg"},
			}}})
		_, _ = w.Write(out)
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

func (f *v77FakeEndpoint) counts() (pings, observes, authBad int, maxWidth float64, marker bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pings, f.observes, f.authBad, f.maxWidth, f.marker
}

func v77WaitState(t *testing.T, a *app, want string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		st := a.connectStatus()
		if st["state"] == want {
			return st
		}
		if want != "ready" && st["state"] == "ready" {
			t.Fatalf("state became ready while waiting for %q: %v", want, st)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("state never became %q: %v", want, a.connectStatus())
	return nil
}

func v77Setup(t *testing.T, mode string) (*app, http.Handler, string, string, *v77FakeEndpoint, *httptest.Server) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ORBITAL_RELAY_URL", "")
	oldDefault := config.DefaultRelayURL
	config.DefaultRelayURL = ""
	t.Cleanup(func() { config.DefaultRelayURL = oldDefault })
	oldDelay := bridgeVerifyRetryDelay.Load()
	bridgeVerifyRetryDelay.Store(int64(time.Millisecond))
	t.Cleanup(func() { bridgeVerifyRetryDelay.Store(oldDelay) })

	a, h := testApp(t)
	cookie, csrf := login(t, a, h)
	fake := &v77FakeEndpoint{mode: mode, token: a.museToken}
	srv := httptest.NewServer(http.HandlerFunc(fake.handler))
	t.Cleanup(srv.Close)
	_, _ = a.store.Update(func(c *config.Config) {
		c.MuseEnabled = true
		c.RelayURL = ""
	})
	endpoint := srv.URL + "/mcp"
	a.bridgeEndpointFn = func() (string, string, bool) { return endpoint, "test", true }
	return a, h, cookie, csrf, fake, srv
}

func TestV77RelayURLPrecedenceAndVersion(t *testing.T) {
	if config.Version != "7.28.13" {
		t.Fatalf("version %q, want 7.23.3", config.Version)
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ORBITAL_RELAY_URL", "")
	oldDefault := config.DefaultRelayURL
	t.Cleanup(func() { config.DefaultRelayURL = oldDefault })
	a, _ := testApp(t)
	_, _ = a.store.Update(func(c *config.Config) { c.RelayURL = "" })

	config.DefaultRelayURL = "https://default.example/"
	if got := a.relayURL(); got != "https://default.example" {
		t.Fatalf("default relay: %q", got)
	}
	_, _ = a.store.Update(func(c *config.Config) { c.RelayURL = "https://user.example/" })
	if got := a.relayURL(); got != "https://user.example" {
		t.Fatalf("user relay must beat default: %q", got)
	}
	if err := os.Setenv("ORBITAL_RELAY_URL", "https://env.example/"); err != nil {
		t.Fatal(err)
	}
	if got := a.relayURL(); got != "https://env.example" {
		t.Fatalf("env relay must beat user+default: %q", got)
	}
	_ = os.Setenv("ORBITAL_RELAY_URL", "")
	config.DefaultRelayURL = ""
	_, _ = a.store.Update(func(c *config.Config) { c.RelayURL = "" })
	if got := a.relayURL(); got != "" {
		t.Fatalf("no relay anywhere must be empty: %q", got)
	}
}

func TestV77VerifyTruncatedObserveNotReadyCopyRefused(t *testing.T) {
	a, h, cookie, csrf, fake, _ := v77Setup(t, "truncated")

	// Copy refuses before verification passes.
	if cp := v77Post(t, h, cookie, csrf, "/api/connect/copy", `{}`); cp["ok"] == true || cp["copyText"] != nil {
		t.Fatalf("copy before verified must refuse: %v", cp)
	}
	// v7.23.3: ping ok + truncated capture = degraded, and
	// degraded is NOT Ready: state stays connecting, verified
	// false, copy refuses (below).
	var st map[string]any
	for i := 0; i < 200; i++ {
		st = a.connectStatus()
		if st["verifyState"] == "degraded" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if st["verifyState"] != "degraded" || st["state"] == "ready" ||
		st["bridgeVerified"] != false || st["verified"] != false {
		t.Fatalf("degraded must not be Ready: %v", st)
	}
	if st["verifyStage"] != "capture" || st["verifyReason"] != "truncated" || st["verifyPingOk"] != true {
		t.Fatalf("degraded diagnostics: %v", st)
	}
	if stage, _ := st["stage"].(string); !strings.Contains(stage, "slow") {
		t.Fatalf("degraded stage must be honest about slow: %q", stage)
	}
	// v7.23.3: degraded copy refused — READY only when verified.
	if cp := v77Post(t, h, cookie, csrf, "/api/connect/copy", `{}`); cp["ok"] == true || cp["copyText"] != nil {
		t.Fatalf("copy after degraded must refuse: %v", cp)
	}
	pings, observes, authBad, maxWidth, marker := fake.counts()
	if pings != 5 || observes != 15 {
		t.Fatalf("want 5 ping + 15 capture attempts, got ping=%d observe=%d", pings, observes)
	}
	if authBad != 0 || maxWidth != 160 || !marker {
		t.Fatalf("verify request shape: authBad=%d maxWidth=%v marker=%v", authBad, maxWidth, marker)
	}
	if a.museLastCall.Load() != 0 {
		t.Fatal("verification must not mark Muse connected")
	}
}

func TestV77VerifyOKReadyCopyAndTokenGenCache(t *testing.T) {
	a, h, cookie, csrf, fake, srv := v77Setup(t, "ok")

	if cp := v77Post(t, h, cookie, csrf, "/api/connect/copy", `{}`); cp["ok"] == true {
		t.Fatalf("copy before verified must refuse: %v", cp)
	}
	st := v77WaitState(t, a, "ready")
	if st["verifyState"] != "verified" || st["bridgeVerified"] != true || st["verified"] != true {
		t.Fatalf("ready status: %v", st)
	}
	// Cached per endpoint+token generation: more polls, no re-verify.
	_ = a.connectStatus()
	_ = a.connectStatus()
	pings, observes, authBad, _, _ := fake.counts()
	if pings != 1 || observes != 1 || authBad != 0 {
		t.Fatalf("cached verify: ping=%d observe=%d authBad=%d", pings, observes, authBad)
	}
	cp := v77Post(t, h, cookie, csrf, "/api/connect/copy", `{}`)
	text, _ := cp["copyText"].(string)
	if cp["ok"] != true || !strings.Contains(text, srv.URL+"/mcp") {
		t.Fatalf("copy after verified: %v", cp)
	}
	if a.museLastCall.Load() != 0 {
		t.Fatal("verification must not mark Muse connected")
	}
	// Token rotation voids the cache: same endpoint re-verifies.
	a.rotateMuseToken()
	if st := a.connectStatus(); st["state"] == "ready" {
		t.Fatalf("rotated token must not stay ready unverified: %v", st)
	}
	v77WaitState(t, a, "ready")
	pings, observes, _, _, _ = fake.counts()
	if pings != 2 || observes != 2 {
		t.Fatalf("re-verify after rotation: ping=%d observe=%d", pings, observes)
	}
}

func TestV77RelayFallbackKeepsURLAndNextConnectRetriesRelay(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ORBITAL_RELAY_URL", "")
	oldDefault := config.DefaultRelayURL
	config.DefaultRelayURL = ""
	t.Cleanup(func() { config.DefaultRelayURL = oldDefault })
	a, h := testApp(t)
	cookie, csrf := login(t, a, h)
	// Invalid tunnel port: fallback Start fails at once, no network.
	a.tunnel = tunnel.New(t.TempDir(), 0)
	_, _ = a.store.Update(func(c *config.Config) { c.RelayURL = "https://127.0.0.1:1" })

	a.relayFallback(false, a.connectGen.Load(), time.Millisecond)

	if got := a.store.Get().RelayURL; got != "https://127.0.0.1:1" {
		t.Fatalf("relay fallback must keep user RelayURL, got %q", got)
	}
	if got := a.relayURL(); got != "https://127.0.0.1:1" {
		t.Fatalf("relayURL after fallback: %q", got)
	}
	if !a.relaySkip.Load() {
		t.Fatal("fallback must mark tunnel phase of this attempt")
	}
	// Next Connect retries the relay first (dead here, so it sits
	// connecting and the fallback timer would tunnel again).
	out := v77Post(t, h, cookie, csrf, "/api/connect/start", `{}`)
	if out["ok"] != true {
		t.Fatalf("next connect start: %v", out)
	}
	if a.relaySkip.Load() {
		t.Fatal("fresh Connect must clear relaySkip and retry relay")
	}
	if _, rs := a.bridgeStates(); rs != "connecting" && rs != "ready" {
		t.Fatalf("fresh Connect must attempt relay again, relayState=%q", rs)
	}
	if got := a.store.Get().RelayURL; got != "https://127.0.0.1:1" {
		t.Fatalf("RelayURL must survive reconnect too, got %q", got)
	}
	_ = v77Post(t, h, cookie, csrf, "/api/connect/disconnect", `{}`)
}

func TestV77SelfVerifyDoesNotMarkConnectedOrTouchQueue(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ORBITAL_RELAY_URL", "")
	a, _ := testApp(t)
	a.mcpSrv = &muse.Server{Store: a.store, Approvals: a.approvals,
		Token: a.museToken, OnCall: a.onMuseCall,
		NextCommand: a.nextMuseCommand, Reply: a.pushMuseReply}
	_, _ = a.store.Update(func(c *config.Config) { c.MuseEnabled = true })
	if _, _, ok := a.queueMuseCommand("hello muse", false); !ok {
		t.Fatal("queue setup")
	}
	call := func(body string) string {
		req := httptest.NewRequest("POST", "http://127.0.0.1:47891/mcp", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+a.museToken())
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		a.mcpHandler().ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("mcp call %d: %s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	out := call(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"desktop_ping","arguments":{"orbital_verify":true}}}`)
	if !strings.Contains(out, "orbital-ok") {
		t.Fatalf("verify ping: %s", out)
	}
	out = call(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"desktop_observe","arguments":{"maxWidth":320,"orbital_verify":true}}}`)
	if !strings.Contains(out, `"type":"image"`) {
		t.Fatalf("verify observe must return image: %.200s", out)
	}
	if a.museLastCall.Load() != 0 {
		t.Fatal("self-verify must not mark Muse connected")
	}
	if a.museQueueLen() != 1 {
		t.Fatal("self-verify must not touch the Muse queue")
	}
	// A real Muse call still marks connected.
	_ = call(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"desktop_ping","arguments":{}}}`)
	if a.museLastCall.Load() == 0 {
		t.Fatal("real Muse call must mark connected")
	}
	if a.museQueueLen() != 1 {
		t.Fatal("ping must not pop the queue")
	}
}
