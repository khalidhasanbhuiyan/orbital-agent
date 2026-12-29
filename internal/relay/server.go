package relay

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Server is the deployable relay (Go version; relay-worker/ has the
// Cloudflare Worker equivalent). Rooms are token hashes; the relay
// forwards opaque MCP JSON and never stores it.
//
// Room-secret auth: the room id is NOT a credential —
// it travels in the Muse-facing endpoint URL, so anyone who has seen
// that URL knows it. The Orbital-side endpoints (/orbital, /poll,
// /respond) therefore require X-Orbital-Relay-Secret, a secret only
// Orbital knows (RelaySecret: HMAC of the persisted pairing token,
// never sent to Muse and not derivable from the room id). Without it
// a room-id holder could hijack the Orbital WebSocket or drain the
// long-poll queue, whose envelopes carry the Bearer pairing token.
//
// Binding: the first Orbital connection binds sha256(secret) as the
// room verifier; later connections must match it (constant-time).
// /mcp independently derives the expected verifier from the presented
// pairing token: if a hijacker bound the room first, the first real
// Muse request detects the mismatch, drops the binding/queue/WS and
// refuses to forward — so a hijacked binding can cause at most a
// reconnect, never a token drain. An operator may instead configure
// one fixed secret (NewServerWithSecret / ORBITAL_RELAY_SECRET); then
// every Orbital connection must present exactly that secret. The
// fixed secret must equal the client's relay secret, so the
// token-derived binding is the recommended default.
type Server struct {
	mu          sync.Mutex
	rooms       map[string]*wsConn
	pending     map[string]chan Envelope
	pendingRoom map[string]string
	queued      map[string][]Envelope    // long-poll queue per room
	assemblies  map[string]*partAssembly // pending id -> part reassembly
	verifiers   map[string]string        // room -> sha256(relay secret) hex
	secret      string                   // optional fixed operator secret
}

func NewServer() *Server { return NewServerWithSecret("") }

// NewServerWithSecret: secret "" selects token-derived room binding
// (see above); a non-empty secret is required verbatim (constant-time)
// on every Orbital-side request.
func NewServerWithSecret(secret string) *Server {
	return &Server{
		rooms: map[string]*wsConn{}, pending: map[string]chan Envelope{},
		pendingRoom: map[string]string{}, queued: map[string][]Envelope{},
		assemblies: map[string]*partAssembly{},
		verifiers:  map[string]string{}, secret: secret,
	}
}

func verifierFor(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

// authOrbital checks the Orbital-side room secret. bind=true (WS
// connect, long-poll) registers the verifier on first use;
// bind=false (/respond) requires an existing binding, so a responder
// can never create one. Returns false => caller answers 401.
func (s *Server) authOrbital(r *http.Request, room string, bind bool) bool {
	secret := r.Header.Get("X-Orbital-Relay-Secret")
	if room == "" || len(secret) < 16 {
		return false
	}
	if s.secret != "" {
		return subtle.ConstantTimeCompare(
			[]byte(verifierFor(secret)), []byte(verifierFor(s.secret))) == 1
	}
	if len(secret) < 32 { // derived secrets are 64 hex chars
		return false
	}
	v := verifierFor(secret)
	s.mu.Lock()
	defer s.mu.Unlock()
	if bound, ok := s.verifiers[room]; ok {
		return subtle.ConstantTimeCompare([]byte(v), []byte(bound)) == 1
	}
	if !bind {
		return false
	}
	s.verifiers[room] = v
	return true
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("orbital-relay-ok"))
	})
	mux.HandleFunc("/orbital", s.handleOrbitalWS)
	mux.HandleFunc("/mcp", s.handleMCP)
	mux.HandleFunc("/poll", s.handlePoll)
	mux.HandleFunc("/respond", s.handleRespond)
	return mux
}

func (s *Server) handleOrbitalWS(w http.ResponseWriter, r *http.Request) {
	room := r.URL.Query().Get("room")
	key := r.Header.Get("Sec-WebSocket-Key")
	if key == "" {
		http.Error(w, "websocket required", http.StatusBadRequest)
		return
	}
	if room == "" || r.Header.Get("X-Orbital-Room") != room || !s.authOrbital(r, room, true) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return
	}
	conn, brw, err := hj.Hijack()
	if err != nil {
		return
	}
	_, _ = brw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + wsAcceptKey(key) + "\r\n\r\n")
	_ = brw.Flush()
	ws := &wsConn{c: conn, r: brw.Reader}
	s.mu.Lock()
	old := s.rooms[room]
	s.rooms[room] = ws
	queued := s.queued[room]
	delete(s.queued, room)
	s.mu.Unlock()
	for _, env := range queued {
		s.mu.Lock()
		_, pending := s.pending[env.ID]
		s.mu.Unlock()
		if !pending {
			continue
		}
		b, _ := json.Marshal(env)
		if err := ws.WriteText(b); err != nil {
			break
		}
	}
	if old != nil {
		old.Close() // outside mu: a blocked close must not freeze the relay
	}
	defer func() {
		s.mu.Lock()
		if s.rooms[room] == ws {
			delete(s.rooms, room)
		}
		s.mu.Unlock()
		// A drop mid-assembly can never complete: fail those pending
		// HTTP requests 502 now instead of leaving them to time out.
		s.failAssemblies(room, ws, "relay connection lost during part reassembly")
		ws.Close()
	}()
	for {
		// Text or binary envelope JSON both accepted.
		_, msg, err := ws.ReadMessage()
		if err != nil {
			return
		}
		var env Envelope
		if json.Unmarshal(msg, &env) != nil {
			continue
		}
		// Final ack only on WS (200 complete / 502 failed); the
		// 202 part-accepted ack is a /respond HTTP status.
		if ack, _ := s.ingestResponse(room, env, ws); ack != nil && ack.Status != 202 {
			b, _ := json.Marshal(*ack)
			_ = ws.WriteText(b)
		}
	}
}

// ingestResponse accepts one Orbital response envelope (WS or
// long-poll /respond) for a pending /mcp request in room. Single
// responses are hash-checked when sha256 is present; kind="part"
// envelopes are reassembled per pending id and the waiting HTTP
// request is answered only once every part is present and both the
// slice hashes and the whole-body hash verify. Corrupt/missing
// parts answer it 502 explicitly — never a partial body.
//
// Returns the ack to send back to Orbital (nil for single/unknown
// envelopes, preserving v1 behaviour) and the HTTP status a
// /respond caller should use: 202 part accepted, 200 complete,
// 502 reassembly failed, 204 single/unknown.
func (s *Server) ingestResponse(room string, env Envelope, owner *wsConn) (*Envelope, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if env.Kind == envelopeKindAck {
		return nil, 204 // acks flow relay->Orbital, never a response
	}
	ch, ok := s.pending[env.ID]
	if !ok || s.pendingRoom[env.ID] != room { // never answer another room
		if env.Kind == envelopeKindPart {
			ack := ackEnvelope(env, 502, "relay reassembly failed: unknown or already-completed response id")
			return &ack, 502
		}
		return nil, 204
	}
	// deliverLocked answers the waiting HTTP request exactly once:
	// pending is removed first, and ch is buffered(1), so sending
	// under the lock cannot block.
	deliverLocked := func(resp Envelope) {
		delete(s.pending, env.ID)
		delete(s.pendingRoom, env.ID)
		if a := s.assemblies[env.ID]; a != nil {
			if a.timer != nil {
				a.timer.Stop()
			}
			delete(s.assemblies, env.ID)
		}
		ch <- resp
	}
	failLocked := func(reason string) (*Envelope, int) {
		body := "relay reassembly failed: " + reason
		deliverLocked(Envelope{
			ID: env.ID, Kind: envelopeKindResponse, FrameID: env.FrameID,
			Status: 502, Body: body,
		})
		ack := ackEnvelope(env, 502, body)
		return &ack, 502
	}

	if env.Kind != envelopeKindPart {
		if env.SHA256 != "" && (!isSHA256Hex(env.SHA256) ||
			!strings.EqualFold(sha256Hex([]byte(env.Body)), env.SHA256)) {
			// Whole-body hash present but wrong: explicit 502.
			body := "relay reassembly failed: response sha256 mismatch"
			deliverLocked(Envelope{
				ID: env.ID, Kind: envelopeKindResponse, FrameID: env.FrameID,
				Status: 502, Body: body,
			})
			ack := ackEnvelope(env, 502, body)
			return &ack, 502
		}
		deliverLocked(env)
		return nil, 204
	}

	if reason := validatePart(env); reason != "" {
		return failLocked(reason)
	}
	status := env.Status
	if status == 0 {
		status = 200
	}
	a := s.assemblies[env.ID]
	if a == nil {
		a = &partAssembly{
			room: room, frameID: env.FrameID, wholeSHA: env.SHA256,
			parts: env.Parts, status: status, slices: map[int]string{},
			owner: owner,
		}
		id, frameID := env.ID, env.FrameID
		a.timer = time.AfterFunc(partAssemblyTimeout, func() {
			s.expireAssembly(id, frameID)
		})
		s.assemblies[env.ID] = a
	} else if a.frameID != env.FrameID || a.parts != env.Parts ||
		!strings.EqualFold(a.wholeSHA, env.SHA256) || a.status != status {
		return failLocked("part frameId/parts/sha256/status disagrees with earlier parts")
	}
	if prev, dup := a.slices[env.Part]; dup {
		if prev != env.Body {
			return failLocked(fmt.Sprintf("duplicate part %d with different body", env.Part))
		}
		// Identical retransmit: accept, still waiting for the rest.
	} else {
		a.slices[env.Part] = env.Body
	}
	if len(a.slices) == a.parts {
		var sb strings.Builder
		for i := 1; i <= a.parts; i++ {
			sb.WriteString(a.slices[i])
		}
		body := sb.String()
		if !strings.EqualFold(sha256Hex([]byte(body)), a.wholeSHA) {
			return failLocked("whole-body sha256 mismatch")
		}
		deliverLocked(Envelope{
			ID: env.ID, Kind: envelopeKindResponse, FrameID: a.frameID,
			Parts: a.parts, SHA256: a.wholeSHA, Status: a.status, Body: body,
		})
		ack := ackEnvelope(env, 200, "")
		return &ack, 200
	}
	if env.Part == env.Parts {
		// Sequenced sender: the final part implies every earlier
		// part was already sent, so any gap is a missing part.
		return failLocked(fmt.Sprintf("missing part(s): got %d of %d", len(a.slices), a.parts))
	}
	ack := ackEnvelope(env, 202, "")
	return &ack, 202
}

// expireAssembly answers a pending request 502 when its parts do
// not complete within partAssemblyTimeout (missing part).
func (s *Server) expireAssembly(id, frameID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.assemblies[id]
	ch, ok := s.pending[id]
	if a == nil || a.frameID != frameID || !ok {
		return
	}
	delete(s.assemblies, id)
	delete(s.pending, id)
	delete(s.pendingRoom, id)
	ch <- Envelope{
		ID: id, Kind: envelopeKindResponse, FrameID: frameID, Status: 502,
		Body: fmt.Sprintf("relay reassembly failed: missing part(s): got %d of %d", len(a.slices), a.parts),
	}
}

// failAssemblies answers every in-flight parted response in room
// 502 (WS dropped mid-assembly). Completed/single pending requests
// are left to their normal timeout.
func (s *Server) failAssemblies(room string, owner *wsConn, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, a := range s.assemblies {
		// Only this connection's assemblies: a replacement WS may
		// already be delivering parts for a newer request.
		if a.room != room || a.owner != owner {
			continue
		}
		if a.timer != nil {
			a.timer.Stop()
		}
		delete(s.assemblies, id)
		if ch, ok := s.pending[id]; ok && s.pendingRoom[id] == room {
			delete(s.pending, id)
			delete(s.pendingRoom, id)
			ch <- Envelope{
				ID: id, Kind: envelopeKindResponse, FrameID: a.frameID,
				Status: 502, Body: "relay reassembly failed: " + reason,
			}
		}
	}
}

// dropPendingLocked removes a pending request and any partial
// assembly for it. Caller holds s.mu. Reports whether a partial
// assembly existed (=> caller answers 502, not 504).
func (s *Server) dropPendingLocked(id string) bool {
	delete(s.pending, id)
	delete(s.pendingRoom, id)
	a := s.assemblies[id]
	if a == nil {
		return false
	}
	if a.timer != nil {
		a.timer.Stop()
	}
	delete(s.assemblies, id)
	return true
}

const maxQueuedPerRoom = 16

func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	room := r.URL.Query().Get("room")
	auth := r.Header.Get("Authorization")
	token := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	if room == "" || token == "" || RoomFor(token) != room {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	// Bind/verify the room verifier against the token-derived secret
	// before anything (above all the Bearer token in the envelope) is
	// forwarded or queued. A mismatched binding means someone else
	// registered this room first: drop it and refuse this request.
	if s.secret == "" {
		want := verifierFor(RelaySecret(token))
		s.mu.Lock()
		bound, ok := s.verifiers[room]
		if ok && subtle.ConstantTimeCompare([]byte(want), []byte(bound)) != 1 {
			delete(s.verifiers, room)
			delete(s.queued, room)
			for id, a := range s.assemblies {
				if a.room == room {
					if a.timer != nil {
						a.timer.Stop()
					}
					delete(s.assemblies, id)
				}
			}
			ws := s.rooms[room]
			delete(s.rooms, room)
			// Fail this room's waiters now instead of hanging 55s.
			for id, ch := range s.pending {
				if s.pendingRoom[id] == room {
					delete(s.pending, id)
					delete(s.pendingRoom, id)
					ch <- Envelope{ID: id, Status: 502, Body: "relay room binding mismatch"}
				}
			}
			s.mu.Unlock()
			if ws != nil {
				ws.Close()
			}
			http.Error(w, "relay room binding mismatch; Orbital must reconnect", http.StatusBadGateway)
			return
		}
		if !ok {
			s.verifiers[room] = want
		}
		s.mu.Unlock()
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, (2<<20)+1))
	if len(body) > 2<<20 {
		http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
		return
	}
	idB := make([]byte, 12)
	_, _ = rand.Read(idB)
	env := Envelope{ID: hex.EncodeToString(idB), Auth: auth, Body: string(body)}
	ch := make(chan Envelope, 1)
	s.mu.Lock()
	ws := s.rooms[room]
	if len(s.pending) >= 256 {
		s.mu.Unlock()
		http.Error(w, "relay busy", http.StatusServiceUnavailable)
		return
	}
	if ws == nil && len(s.queued[room]) >= maxQueuedPerRoom {
		s.mu.Unlock()
		http.Error(w, "orbital offline (queue full)", http.StatusServiceUnavailable)
		return
	}
	s.pending[env.ID] = ch
	s.pendingRoom[env.ID] = room
	if ws == nil {
		s.queued[room] = append(s.queued[room], env) // long-poll fallback
	}
	s.mu.Unlock()
	if ws != nil {
		b, _ := json.Marshal(env)
		if err := ws.WriteText(b); err != nil {
			s.mu.Lock()
			s.dropPendingLocked(env.ID)
			s.mu.Unlock()
			http.Error(w, "orbital offline", http.StatusBadGateway)
			return
		}
	}
	select {
	case resp := <-ch:
		w.Header().Set("Content-Type", "application/json")
		if resp.Status >= 200 && resp.Status <= 599 {
			w.WriteHeader(resp.Status)
		}
		_, _ = w.Write([]byte(resp.Body))
	case <-time.After(55 * time.Second):
		s.mu.Lock()
		partial := s.dropPendingLocked(env.ID)
		// Also drop the queued copy so a stale envelope (with token)
		// is not delivered long after the caller gave up.
		if q := s.queued[room]; len(q) > 0 {
			kept := q[:0]
			for _, e := range q {
				if e.ID != env.ID {
					kept = append(kept, e)
				}
			}
			s.queued[room] = kept
		}
		s.mu.Unlock()
		if partial {
			// Parts arrived but never completed: explicit 502,
			// never the partial body.
			http.Error(w, "relay reassembly failed: missing part(s)", http.StatusBadGateway)
			return
		}
		http.Error(w, "orbital did not answer", http.StatusGatewayTimeout)
	case <-r.Context().Done():
		s.mu.Lock()
		s.dropPendingLocked(env.ID)
		if q := s.queued[room]; len(q) > 0 {
			kept := q[:0]
			for _, e := range q {
				if e.ID != env.ID {
					kept = append(kept, e)
				}
			}
			s.queued[room] = kept
		}
		s.mu.Unlock()
	}
}

func (s *Server) handlePoll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	room := r.URL.Query().Get("room")
	if !s.authOrbital(r, room, true) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		if q := s.queued[room]; len(q) > 0 {
			env := q[0]
			s.queued[room] = q[1:]
			s.mu.Unlock()
			_ = json.NewEncoder(w).Encode(env)
			return
		}
		s.mu.Unlock()
		select {
		case <-r.Context().Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRespond(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	room := r.URL.Query().Get("room")
	if !s.authOrbital(r, room, false) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var env Envelope
	if json.NewDecoder(io.LimitReader(r.Body, (8<<20)+1)).Decode(&env) != nil {
		http.Error(w, "bad envelope", http.StatusBadRequest)
		return
	}
	// Same part reassembly as the WS path: 202 = part
	// accepted, 200 + ack = complete/verified, 502 + ack =
	// reassembly failed; single/unknown stays 204 (v1 compat).
	ack, code := s.ingestResponse(room, env, nil)
	if ack == nil {
		w.WriteHeader(code)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(*ack)
}
