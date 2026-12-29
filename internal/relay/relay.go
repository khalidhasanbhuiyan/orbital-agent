package relay

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Envelope is one forwarded MCP request/response. The v2 fields
// (kind/part/parts/sha256/partSha256/frameId, v7.7) are optional:
// see envelope.go for the parted-response protocol.
type Envelope struct {
	ID         string `json:"id"`
	Auth       string `json:"auth,omitempty"`
	Body       string `json:"body"`
	Status     int    `json:"status,omitempty"`
	Kind       string `json:"kind,omitempty"`       // ""|"response"|"part"|"ack"
	Part       int    `json:"part,omitempty"`       // 1-based slice index
	Parts      int    `json:"parts,omitempty"`      // total slices
	SHA256     string `json:"sha256,omitempty"`     // whole-body SHA-256 hex
	PartSHA256 string `json:"partSha256,omitempty"` // this slice's SHA-256 hex
	FrameID    string `json:"frameId,omitempty"`    // groups one response's parts
}

// RoomFor derives the relay room from the pairing token. The relay
// only ever sees the hash; Orbital still verifies the real bearer
// token inside every forwarded request.
func RoomFor(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])[:32]
}

// RelaySecret is the Orbital-side room secret: an
// HMAC of the persisted pairing token under a dedicated label. The
// room id (in the Muse-facing URL) cannot be reversed into it, and
// it is only ever sent Orbital -> relay, never to Muse. Deriving it
// from the already-persisted token means no extra secret to store or
// configure; rotating the pairing token rotates it too.
func RelaySecret(token string) string {
	m := hmac.New(sha256.New, []byte(token))
	m.Write([]byte("orbital-relay-room-secret-v1"))
	return hex.EncodeToString(m.Sum(nil))
}

// Client is Orbital's outbound relay connection.
type Client struct {
	lifeMu   sync.Mutex // serializes Start/Stop so a Stop cannot be overtaken
	mu       sync.Mutex
	state    string // stopped|connecting|ready|failed|not_configured
	detail   string
	relayURL string
	room     string
	lastMuse time.Time
	verified bool // legacy: nonce ping verified (== verifiedPing once ready)
	// verify detail: verifiedPing = nonce echo round-trip;
	// verifiedObserve = observe-size (32 KiB pad) echo also intact.
	// verifiedObserve stays false when the MCP side does not pad —
	// the relay is still ready, just not observe-proven.
	verifiedPing    bool
	verifiedObserve bool
	ackMu           sync.Mutex
	acks            map[string]chan Envelope // id+frameId -> final ack waiter
	cancel          context.CancelFunc
	onState         func(string)
	transport       string // wss|longpoll
	gen             int
}

// validRelayBase: https anywhere, http only on true loopback, no
// userinfo/query/fragment (paths are joined onto the base).
func validRelayBase(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	if u.Scheme != "http" {
		return false
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// relayHTTPClient refuses redirect downgrade to plain http (the
// verify request carries the Bearer pairing token).
func relayHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("too many redirects")
		}
		if req.URL.Scheme != "https" && !validRelayBase(req.URL.Scheme+"://"+req.URL.Host) {
			return fmt.Errorf("relay refused: non-HTTPS redirect")
		}
		return nil
	}}
}

func NewClient() *Client {
	return &Client{state: "not_configured", detail: "Relay not set up", acks: map[string]chan Envelope{}}
}

func (c *Client) SetStateCallback(fn func(string)) { c.mu.Lock(); c.onState = fn; c.mu.Unlock() }

func (c *Client) set(state, detail string) {
	c.mu.Lock()
	c.state, c.detail = state, detail
	fn := c.onState
	c.mu.Unlock()
	if fn != nil {
		fn(state)
	}
}

// Endpoint is the stable Muse-facing MCP URL when ready.
func (c *Client) Endpoint() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != "ready" || c.relayURL == "" {
		return ""
	}
	return strings.TrimSuffix(c.relayURL, "/") + "/mcp?room=" + c.room
}

// Status includes the three lights: Local / Relay / Muse.
func (c *Client) Status(localOK bool) map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	muse := "waiting"
	if !c.lastMuse.IsZero() && time.Since(c.lastMuse) <= 15*time.Minute {
		muse = "connected"
	}
	relayLight := "off"
	if c.state == "ready" {
		relayLight = "on"
	} else if c.state == "connecting" {
		relayLight = "connecting"
	}
	local := "off"
	if localOK {
		local = "on"
	}
	return map[string]any{
		"relayState": c.state, "relayDetail": c.detail, "transport": c.transport,
		"verified": c.verified, "verifiedPing": c.verifiedPing,
		"verifiedObserve": c.verifiedObserve,
		"lights":          map[string]any{"local": local, "relay": relayLight, "muse": muse},
		"lightsBn":        fmt.Sprintf("Local %s · Relay %s · Muse %s", local, relayLight, muse),
	}
}

func (c *Client) Stop() {
	c.lifeMu.Lock()
	defer c.lifeMu.Unlock()
	c.stopLocked()
}

func (c *Client) stopLocked() {
	c.mu.Lock()
	c.gen++
	c.verified, c.verifiedPing, c.verifiedObserve = false, false, false
	cancel := c.cancel
	c.cancel = nil
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	c.set("stopped", "Relay stopped")
}

// Start connects outbound to relayURL and serves handler (the MCP
// server) for forwarded requests. Reconnects with backoff; falls
// back to long-poll when WSS is blocked.
func (c *Client) Start(relayURL, token string, handler http.Handler) {
	c.lifeMu.Lock()
	defer c.lifeMu.Unlock()
	c.stopLocked()
	relayURL = strings.TrimSuffix(strings.TrimSpace(relayURL), "/")
	// Normalize ws schemes: every other relay path (verify/poll/
	// respond/endpoint) is HTTP(S); a wss:// base would break them.
	relayURL = strings.Replace(relayURL, "wss://", "https://", 1)
	relayURL = strings.Replace(relayURL, "ws://", "http://", 1)
	if relayURL == "" {
		c.set("not_configured", "Relay URL not set — use tunnel fallback or set up relay (Settings).")
		return
	}
	if !validRelayBase(relayURL) {
		// Never send the pairing token / relay secret to a plain-http
		// non-loopback or credential-bearing URL (env/config bypass
		// the settings-page validation).
		c.set("failed", "Relay URL is not safe (https required) — check Settings.")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.mu.Lock()
	c.gen++
	gen := c.gen
	c.relayURL, c.room, c.cancel = relayURL, RoomFor(token), cancel
	c.verified, c.verifiedPing, c.verifiedObserve = false, false, false
	c.mu.Unlock()
	c.set("connecting", "Connecting to relay…")
	go c.loop(ctx, gen, relayURL, token, handler)
}

// fastLane: non-mutating / queue tools must not wait behind a 25s
// orbital_wait_command (or a long mutating tool): ping, reply and
// stop stay instant on the persistent connection.
func fastLane(body string) bool {
	var req struct {
		Params struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	if json.Unmarshal([]byte(body), &req) != nil {
		return false
	}
	switch req.Params.Name {
	case "desktop_ping", "desktop_status", "orbital_verify", "orbital_wait_command", "orbital_next_command", "orbital_reply", "approval_status", "session_stop":
		return true
	}
	return false
}
func (c *Client) execute(handler http.Handler, env Envelope) Envelope {
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(env.Body))
	req.Header.Set("Authorization", env.Auth)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code == 200 && !strings.Contains(env.Body, "orbital_verify") {
		c.mu.Lock()
		c.lastMuse = time.Now()
		c.mu.Unlock()
	}
	return Envelope{ID: env.ID, Status: rec.Code, Body: rec.Body.String()}
}

// jitterDelay returns base/2..base (equal jitter, frac in [0,1]):
// reconnects spread out instead of thundering in lockstep, while
// the delay never exceeds the current backoff cap.
func jitterDelay(base time.Duration, frac float64) time.Duration {
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	return base/2 + time.Duration(frac*float64(base/2))
}

func nextBackoff(cur time.Duration) time.Duration {
	if cur < 30*time.Second {
		return cur * 2
	}
	return cur
}

func (c *Client) stateIsReady() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state == "ready"
}

func (c *Client) loop(ctx context.Context, gen int, relayURL, token string, handler http.Handler) {
	backoff := time.Second
	wsFails := 0
	for ctx.Err() == nil {
		// Capture reachedReady BEFORE set("connecting") overwrites
		// the state the finished attempt left behind.
		reachedReady := false
		if wsFails >= 3 {
			// Long-poll fallback: WSS blocked by network/proxy.
			c.mu.Lock()
			c.transport = "longpoll"
			c.mu.Unlock()
			err := c.pollLoop(ctx, gen, relayURL, token, handler)
			reachedReady = c.stateIsReady()
			if err != nil && ctx.Err() == nil {
				c.set("connecting", "Relay long-poll reconnecting…")
			}
			wsFails = 0
		} else {
			c.mu.Lock()
			c.transport = "wss"
			c.mu.Unlock()
			err := c.wsLoop(ctx, gen, relayURL, token, handler)
			reachedReady = c.stateIsReady()
			if err != nil && ctx.Err() == nil {
				wsFails++
				c.set("connecting", "Relay reconnecting…")
			}
		}
		if ctx.Err() == nil {
			// Hijack-first heal: a mismatched binding 401s dial/poll
			// forever; one token-valid /mcp probe clears it.
			_, _, _ = c.verifyOnce(ctx, relayURL, token, newFrameID(), 0, 10*time.Second)
		}
		// Reset backoff (and the WS-failure count) after a
		// connection that reached ready: it proved the path, so
		// the next reconnect starts fast again instead of
		// inheriting a long penalty from earlier failures.
		c.mu.Lock()
		c.verified, c.verifiedPing, c.verifiedObserve = false, false, false
		c.mu.Unlock()
		if reachedReady {
			backoff = time.Second
			wsFails = 0
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(jitterDelay(backoff, mrand.Float64())):
		}
		backoff = nextBackoff(backoff)
	}
}

// --- final-ack registry (parted responses, v7.7) ---

func ackKey(id, frameID string) string { return id + "\x00" + frameID }

// registerAck installs the waiter for a parted response's final ack
// BEFORE any part is sent, so an early nack cannot be missed.
func (c *Client) registerAck(first Envelope) (chan Envelope, func()) {
	ch := make(chan Envelope, 1)
	key := ackKey(first.ID, first.FrameID)
	c.ackMu.Lock()
	if c.acks == nil {
		c.acks = map[string]chan Envelope{}
	}
	c.acks[key] = ch
	c.ackMu.Unlock()
	return ch, func() {
		c.ackMu.Lock()
		delete(c.acks, key)
		c.ackMu.Unlock()
	}
}

func (c *Client) dispatchAck(env Envelope) {
	c.ackMu.Lock()
	ch := c.acks[ackKey(env.ID, env.FrameID)]
	c.ackMu.Unlock()
	if ch != nil {
		select {
		case ch <- env:
		default: // duplicate ack; waiter already has one
		}
	}
}

// sendWSResponse sends one executed response over the WebSocket,
// parted when over the threshold, and for a parted response waits
// for the relay's final ack (200 = reassembled+hash-verified).
// A nack or ack timeout is an explicit error: the caller tears the
// connection down and reconnects rather than assuming delivery.
func (c *Client) sendWSResponse(ctx context.Context, ws *wsConn, resp Envelope) error {
	envs := splitResponse(resp)
	var ackCh chan Envelope
	if len(envs) > 1 {
		var unregister func()
		ackCh, unregister = c.registerAck(envs[0])
		defer unregister()
	}
	for _, env := range envs {
		b, _ := json.Marshal(env)
		if err := ws.WriteText(b); err != nil {
			return err
		}
	}
	if ackCh == nil {
		return nil
	}
	timer := time.NewTimer(ackTimeout)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return fmt.Errorf("relay final ack timeout for %d-part response", len(envs))
		case ack := <-ackCh:
			if ack.Status == 202 {
				continue // part accepted; final ack still expected
			}
			if ack.Status != 200 {
				return fmt.Errorf("relay reassembly nack %d: %s", ack.Status, ack.Body)
			}
			return nil
		}
	}
}

// sendPollResponse is sendWSResponse for long-poll: part envelopes
// go through /respond one by one (202 = part accepted); the final
// part must answer 200 with the matching ack envelope.
func (c *Client) sendPollResponse(ctx context.Context, client *http.Client, relayURL, room, token string, resp Envelope) error {
	envs := splitResponse(resp)
	for i, env := range envs {
		ob, _ := json.Marshal(env)
		rreq, _ := http.NewRequestWithContext(ctx, http.MethodPost, relayURL+"/respond?room="+room, bytes.NewReader(ob))
		rreq.Header.Set("X-Orbital-Relay-Secret", RelaySecret(token))
		rresp, err := client.Do(rreq)
		if err != nil {
			return err
		}
		b, _ := io.ReadAll(io.LimitReader(rresp.Body, 64<<10))
		rresp.Body.Close()
		last := i == len(envs)-1
		switch {
		case len(envs) == 1:
			if rresp.StatusCode != 204 && rresp.StatusCode != 200 {
				return fmt.Errorf("relay respond http %d", rresp.StatusCode)
			}
		case !last:
			if rresp.StatusCode != 202 && rresp.StatusCode != 204 {
				return fmt.Errorf("relay part %d/%d rejected http %d: %s", env.Part, env.Parts, rresp.StatusCode, strings.TrimSpace(string(b)))
			}
		default:
			var ack Envelope
			if rresp.StatusCode != 200 || json.Unmarshal(b, &ack) != nil ||
				ack.Kind != envelopeKindAck || ack.ID != env.ID ||
				ack.FrameID != env.FrameID || ack.Status != 200 {
				return fmt.Errorf("relay final ack missing/invalid http %d: %s", rresp.StatusCode, strings.TrimSpace(string(b)))
			}
		}
	}
	return nil
}

func (c *Client) wsLoop(ctx context.Context, gen int, relayURL, token string, handler http.Handler) error {
	ws, err := dialWS(relayURL, RoomFor(token), RelaySecret(token))
	if err != nil {
		return err
	}
	done := make(chan struct{})
	defer close(done)
	defer ws.Close()
	go func() { <-ctx.Done(); ws.Close() }()
	errCh := make(chan error, 1)
	var failOnce sync.Once
	fail := func(err error) { failOnce.Do(func() { errCh <- err }) }
	// Reader first: nonce verify round-trip needs it answering.
	// Requests execute one at a time (execMu) in their own
	// goroutines so the reader stays free to dispatch the final
	// ack a parted response is waiting for.
	var execMu sync.Mutex
	go func() {
		for {
			_, msg, err := ws.ReadMessage()
			if err != nil {
				fail(err)
				return
			}
			var env Envelope
			if json.Unmarshal(msg, &env) != nil || env.ID == "" {
				continue
			}
			if env.Kind == envelopeKindAck {
				c.dispatchAck(env)
				continue
			}
			go func(env Envelope) {
				if !fastLane(env.Body) {
					execMu.Lock()
					defer execMu.Unlock()
				}
				select {
				case <-done:
					return // stale request from a dead connection
				default:
				}
				resp := c.execute(handler, env)
				if err := c.sendWSResponse(ctx, ws, resp); err != nil {
					fail(err)
				}
			}(env)
		}
	}()
	if err := c.verify(ctx, gen, relayURL, token); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	c.mu.Lock()
	if gen != c.gen {
		c.mu.Unlock()
		return context.Canceled
	}
	c.verified = true
	c.mu.Unlock()
	c.set("ready", "Relay ready — Muse can connect")
	go func() {
		t := time.NewTicker(25 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if err := ws.WritePing([]byte("orbital")); err != nil {
					fail(err) // half-open: reconnect instead of staying "ready"
					return
				}
			}
		}
	}()
	return <-errCh
}

// verify proves Muse's exact path through the relay: first a nonce
// ping (orbital_verify echo), then an observe-size payload
// (orbital_verify with padBytes=32768). The ping must succeed. The
// observe check is tolerant: if the MCP side does not support
// padding (small echo, error, timeout) the relay still becomes
// ready on the ping, with Status verifiedObserve=false.
func (c *Client) verify(ctx context.Context, gen int, relayURL, token string) error {
	nonce := newFrameID()
	b, status, err := c.verifyOnce(ctx, relayURL, token, nonce, 0, 20*time.Second)
	if err != nil || status != 200 || !strings.Contains(string(b), nonce) {
		c.markVerified(gen, false, false)
		if err != nil {
			return err
		}
		return fmt.Errorf("relay verify failed http %d", status)
	}
	c.markVerified(gen, true, false)

	nonce = newFrameID()
	b, status, err = c.verifyOnce(ctx, relayURL, token, nonce, verifyObservePadBytes, 15*time.Second)
	observeOK := err == nil && status == 200 &&
		strings.Contains(string(b), nonce) && len(b) >= verifyObservePadBytes
	c.markVerified(gen, true, observeOK)
	return nil
}

func (c *Client) markVerified(gen int, ping, observe bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if gen != c.gen {
		return
	}
	c.verifiedPing, c.verifiedObserve = ping, observe
	c.verified = ping
}

func (c *Client) verifyOnce(ctx context.Context, relayURL, token, nonce string, padBytes int, timeout time.Duration) ([]byte, int, error) {
	args := fmt.Sprintf(`{"nonce":%q}`, nonce)
	if padBytes > 0 {
		args = fmt.Sprintf(`{"nonce":%q,"padBytes":%d}`, nonce, padBytes)
	}
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"orbital_verify","arguments":%s}}`, args)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		relayURL+"/mcp?room="+RoomFor(token), strings.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	client := relayHTTPClient(timeout)
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return b, resp.StatusCode, nil
}

func (c *Client) pollLoop(ctx context.Context, gen int, relayURL, token string, handler http.Handler) error {
	client := relayHTTPClient(35 * time.Second)
	room := ""
	c.mu.Lock()
	room = c.room
	c.mu.Unlock()
	ready := false // ready only after first successful poll
	var execMu sync.Mutex
	for ctx.Err() == nil {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, relayURL+"/poll?room="+room, nil)
		req.Header.Set("X-Orbital-Relay-Secret", RelaySecret(token))
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		resp.Body.Close()
		if resp.StatusCode != 200 && resp.StatusCode != 204 {
			return fmt.Errorf("poll http %d", resp.StatusCode)
		}
		if !ready {
			c.mu.Lock()
			current := gen == c.gen
			c.mu.Unlock()
			if !current || ctx.Err() != nil {
				return context.Canceled
			}
			ready = true
			c.mu.Lock()
			c.verified = true
			c.mu.Unlock()
			c.set("ready", "Relay ready (long-poll) — Muse can connect")
			// Prove the path too: the verify requests queue through
			// /mcp and this loop answers them on later polls, so
			// verify must run beside the loop, not inside it.
			// Failure only clears the verified flags; the poll
			// transport itself is already proven by polling.
			go func() { _ = c.verify(ctx, gen, relayURL, token) }()
		}
		if resp.StatusCode == 204 || len(bytes.TrimSpace(b)) == 0 {
			continue
		}
		var env Envelope
		if json.Unmarshal(b, &env) != nil || env.Kind == envelopeKindAck {
			continue
		}
		go func(env Envelope) {
			if !fastLane(env.Body) {
				execMu.Lock()
				defer execMu.Unlock()
			}
			out := c.execute(handler, env)
			_ = c.sendPollResponse(ctx, client, relayURL, room, token, out)
		}(env)
	}
	return ctx.Err()
}
