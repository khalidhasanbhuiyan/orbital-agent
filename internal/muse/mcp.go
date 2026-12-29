package muse

import (
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"orbital-agent/internal/config"
	"orbital-agent/internal/security"
	"orbital-agent/internal/system"
)

type Server struct {
	Store     *config.Store
	Approvals *security.Approvals
	Token     func() string // DPAPI credstore pairing token
	// IsStopped is the Stop latch; MCP actions refuse while stopped.
	IsStopped func() bool
	// hands/eyes/voice callbacks wired by main.
	Speak   func(text, lang string) error
	Overlay func(kind string, x, y int, text string) error
	OnStop  func()
	Status  func() map[string]any
	// OnCall fires on every authenticated tool call (v5.8: Muse
	// brain status waiting vs connected).
	OnCall func(tool string)
	// NextCommand pops one user command queued in Orbital while the
	// Muse brain is selected; "" when the queue is empty.
	NextCommand func() string
	// WaitCommand long-polls up to timeoutSec for a queued command.
	WaitCommand func(timeoutSec int) string
	// Gate serialises MCP actions with local dispatch/fast
	// commands (FIFO + client-ID dedupe + stop generation).
	// Nil uses system.DefaultActionGate().
	Gate *system.ActionGate
	// Reply delivers Muse's answer into Orbital chat as
	// Orbital's own personality (+ optional speech).
	Reply func(text string, speak bool, commandID string)
	// SendFileChunk receives one chunk of a file sent back into
	// Orbital chat; returns a status line for the caller.
	SendFileChunk func(c FileChunk) (string, error)
	// multi-frame screenshot store (frame_store.go): up to 4
	// captured frames, 5m TTL, cleared on Stop. desktop_observe,
	// capture_screen and capture_screen_chunk all cache here so a
	// truncated caller can fetch the same frame in verified parts.
	frames frameStore
}

// ObserveJPEGBytes: v6.4 live tunnel still truncated ~32KB observe
// JSON, so default observe/capture JPEG budget is 9KB (~12KB base64,
// whole JSON <16KB). The exact frame is cached so a truncated
// caller can re-fetch it via capture_screen_chunk parts; a fresh
// chunk capture uses the larger FrameChunkJPEGBytes budget.
const ObserveJPEGBytes = 9_000

// approve: same autonomy policy as local UI — ordinary
// click/type/open/hotkey/media run immediately with no Allow card,
// Safe Mode: ON restricted (tier>=2 asks), OFF unrestricted
// Tier1-2; Tier3 + hard floor payment/personal/credentials always
// needs local approval the remote caller can never grant itself.
func (s *Server) gate() *system.ActionGate {
	if s.Gate != nil {
		return s.Gate
	}
	return system.DefaultActionGate()
}

// runGated executes run under one FIFO gate turn. duplicateID != 0
// means this client action ID already ran (or is queued) and run
// was NOT executed again; aborted means Stop bumped the generation
// while queued.
func (s *Server) runGated(clientID string, run func() system.ActionResult) (res system.ActionResult, duplicateID uint64, aborted bool) {
	gr := s.gate().Acquire(clientID)
	if gr.DuplicateID != 0 {
		return system.ActionResult{}, gr.DuplicateID, false
	}
	if gr.Aborted || gr.Lease == nil {
		return system.ActionResult{OK: false, Outcome: system.OutcomeFailed,
			Message: "Stopped by user: action not executed."}, 0, true
	}
	defer gr.Lease.Release()
	system.ClearAgentCursor()
	res = run().FinalizeOutcome()
	if res.ID == 0 {
		res.ID = gr.Lease.ID()
	}
	return res, 0, false
}

// dispatchGate is the single gate (security.DispatchGate) built
// from the live config: read-only/guide/stop block mutating MCP
// actions at dispatch, Ask-every-time and DualCheck apply exactly
// as in local brain plans — the bridge is not a bypass surface.
func (s *Server) dispatchGate() security.DispatchGate {
	g := security.DispatchGate{Stopped: s.IsStopped != nil && s.IsStopped()}
	if s.Store != nil {
		cfg := s.Store.Get()
		g.GuideMode = cfg.GuideMode
		g.ReadOnlyMode = cfg.ControlMode == "readonly"
		g.Policy = security.ApprovalPolicy{
			SafeMode: cfg.SafeMode, AskEveryTime: cfg.SafetyLevel == "ask",
			DualCheck: cfg.DualCheck,
		}
	}
	return g
}

func (s *Server) approve(action, target, clientID string, run func() system.ActionResult) (any, *rpcError) {
	tier, desc := security.Classify(action, target)
	decision, reason := s.dispatchGate().Check(action, target, tier, false)
	if decision == security.DecisionBlocked {
		return textContent("Blocked: " + reason + ". Ask the user to switch Orbital to Do mode / press Resume."), nil
	}
	if decision == security.DecisionAllow {
		res, dupID, _ := s.runGated(clientID, run)
		if dupID != 0 {
			return textContent(fmt.Sprintf("Duplicate action ignored: client action already executed as actionId=%d.", dupID)), nil
		}
		out := res.Message
		if res.Output != "" {
			out += "\n" + res.Output
		}
		if res.Outcome != "" {
			out += "\noutcome=" + res.Outcome
		}
		return textContent(out), nil
	}
	if s.Approvals == nil {
		return textContent("Blocked: approval system unavailable."), nil
	}
	id := s.Approvals.CreateForAction(action, desc+" (via Muse)", target, tier, func() (string, error) {
		// Re-check the gate at execution: a mode switch to
		// read-only/guide or Stop after approval creation blocks.
		if d, r := s.dispatchGate().Check(action, target, tier, false); d == security.DecisionBlocked {
			return "Blocked: " + r + ": action not executed.", nil
		}
		res, dupID, _ := s.runGated(clientID, run)
		if dupID != 0 {
			return fmt.Sprintf("Duplicate action ignored: client action already executed as actionId=%d.", dupID), nil
		}
		out := res.Message
		if res.Output != "" {
			out += "\n" + res.Output
		}
		if res.Outcome != "" {
			out += "\noutcome=" + res.Outcome
		}
		return out, nil
	})
	if id == "" {
		return textContent("Blocked: too many pending approvals in Orbital. Ask the user to clear them first."), nil
	}
	return textContent("Approval required in Orbital Agent. approvalId=" + id + " action=" + security.CanonicalDescription(action, target, desc) + ". Ask the user to approve it in the Orbital window, then check result."), nil
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func ToolNames() []string {
	out := make([]string, 0, len(mcpTools))
	for _, t := range mcpTools {
		out = append(out, t.Name)
	}
	return out
}

var mcpTools = []toolDef{
	{
		Name:        "desktop_ping",
		Description: "Test the Orbital bridge connection. Returns orbital-ok and version.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	},
	{
		Name:        "desktop_observe",
		Description: "Observe the laptop: system info, open windows, and a privacy-safe screenshot. The text header carries frameId, frameSha256, parts and totalBytes for the exact image sent; if the response arrives truncated, do not recapture -- fetch that same frame with capture_screen_chunk part=0..parts-1 passing that frameId, verify partSha256/frameSha256, then capture_frame_ack.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"maxWidth": map[string]any{"type": "integer"}}},
	},
	{
		Name:        "desktop_act",
		Description: "Act on the laptop. action: click|type|open|hotkey|media|scroll. Clicks need local approval unless known-safe context is given.",
		InputSchema: map[string]any{"type": "object", "required": []string{"action"}, "properties": map[string]any{
			"action": map[string]any{"type": "string"}, "x": map[string]any{"type": "integer"},
			"y": map[string]any{"type": "integer"}, "button": map[string]any{"type": "string"},
			"text": map[string]any{"type": "string"}, "target": map[string]any{"type": "string"},
			"combo": map[string]any{"type": "string"}, "label": map[string]any{"type": "string"}, "doubleClick": map[string]any{"type": "boolean"}, "delta": map[string]any{"type": "integer"}, "clientId": map[string]any{"type": "string", "description": "Optional idempotency key: repeating the same clientId does not run the action twice."}}},
	},
	{
		Name:        "get_system_info",
		Description: "Returns live laptop OS, RAM, battery, screen resolution, and active window title.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	},
	{
		Name:        "capture_screen",
		Description: "Captures a live JPEG screenshot of the laptop screen. A text header alongside the image carries frameId, frameSha256, parts and totalBytes for the exact image sent; if truncated, fetch that same frame via capture_screen_chunk with that frameId (no recapture), verify hashes, then capture_frame_ack.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"maxWidth": map[string]any{"type": "integer", "description": "Optional max width (default 1280)."},
			},
		},
	},
	{
		Name:        "capture_screen_chunk",
		Description: "Chunked screenshot v2 for tunnels that truncate large responses. part=0 WITHOUT frameId captures a new JPEG (up to 120KB), caches it (max 4 frames, 5m TTL) and returns part 0; any part WITH frameId (including part=0, e.g. from desktop_observe/capture_screen) serves that exact cached frame -- parts are idempotent, retryable in any order, and frameId is required for part>0. Each response is header lines frameId, part, parts, partBytes, totalBytes, partSha256, frameSha256, then data=<base64 of the raw 4096-byte part>. Verify partSha256 over the decoded raw bytes, concatenate raw bytes in part order (not base64 text), verify totalBytes+frameSha256, then capture_frame_ack. Stale/unknown/expired frameId is an explicit error, never a silent recapture: restart at part=0 without frameId; never mix frameIds.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"part": map[string]any{"type": "integer"}, "maxWidth": map[string]any{"type": "integer"},
			"frameId": map[string]any{"type": "string"}}},
	},
	{
		Name:        "capture_frame_ack",
		Description: "Acknowledge chunked-frame parts you hold: {frameId, have:[part numbers]}. Returns missing=[...] and complete=true|false; fetch only missing parts via capture_screen_chunk with the same frameId and ack again. A complete ack releases the cached frame. Unknown/stale frameId is an explicit error (restart capture_screen_chunk at part=0 without frameId). Duplicate/out-of-range have entries are ignored.",
		InputSchema: map[string]any{"type": "object", "required": []string{"frameId", "have"}, "properties": map[string]any{
			"frameId": map[string]any{"type": "string"},
			"have":    map[string]any{"type": "array", "items": map[string]any{"type": "integer"}}}},
	},
	{
		Name:        "list_windows",
		Description: "Lists open visible top-level windows on the laptop.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	},
	{
		Name:        "open_app",
		Description: "Opens an application name (notepad, chrome, calculator, explorer, vscode, etc.) or URL.",
		InputSchema: map[string]any{
			"type":       "object",
			"required":   []string{"target"},
			"properties": map[string]any{"target": map[string]any{"type": "string"}},
		},
	},
	{
		Name:        "type_text",
		Description: "Types Unicode text (English or Bangla) into the currently focused window.",
		InputSchema: map[string]any{
			"type":       "object",
			"required":   []string{"text"},
			"properties": map[string]any{"text": map[string]any{"type": "string"}},
		},
	},
	{
		Name:        "click_screen",
		Description: "Clicks at absolute (x, y) pixel coordinates on the laptop screen.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"x", "y"},
			"properties": map[string]any{
				"x":           map[string]any{"type": "integer"},
				"y":           map[string]any{"type": "integer"},
				"button":      map[string]any{"type": "string", "enum": []string{"left", "right", "middle"}},
				"doubleClick": map[string]any{"type": "boolean"},
				"label":       map[string]any{"type": "string"},
			},
		},
	},
	{
		Name:        "press_hotkey",
		Description: "Sends a keyboard shortcut such as ctrl+c, alt+tab, win+d, ctrl+s.",
		InputSchema: map[string]any{
			"type":       "object",
			"required":   []string{"combo"},
			"properties": map[string]any{"combo": map[string]any{"type": "string"}},
		},
	},
	{
		Name:        "media_control",
		Description: "Controls laptop volume or media playback.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]any{
				"action": map[string]any{"type": "string", "enum": []string{"vol_up", "vol_down", "mute", "play_pause", "next", "prev"}},
			},
		},
	},
	{
		Name:        "orbital_verify",
		Description: "Nonce round-trip health check: echoes nonce + version.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"nonce": map[string]any{"type": "string"}, "padBytes": map[string]any{"type": "integer", "description": "Optional: pad echo to at least this many bytes (max 262144) to verify observe-size payloads survive the bridge."}}},
	},
	{
		Name:        "orbital_next_command",
		Description: "Get the next command the user gave Orbital while the Muse brain is selected. Empty when none is queued. Commands persist until you answer with orbital_reply (pass the [orbital-command-id] as commandId); unanswered ones are re-delivered. Check desktop_status pendingUserCommands.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	},
	{
		Name:        "orbital_wait_command",
		Description: "Wait for the next queued user command (long-poll, returns the instant one arrives; empty after timeoutSec, max 25). Prefer this over polling orbital_next_command: loop it to stay connected with instant response.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"timeoutSec": map[string]any{"type": "integer", "description": "Seconds to wait, 1-25 (default 25)."}}},
	},
	{
		Name:        "orbital_reply",
		Description: "Answer the user's queued question AS Orbital (Orbital personality, user's language, exactly what they asked). Shown in Orbital chat; speak=true also speaks it aloud (use for voice questions).",
		InputSchema: map[string]any{"type": "object", "required": []string{"text"}, "properties": map[string]any{
			"text": map[string]any{"type": "string"}, "speak": map[string]any{"type": "boolean"}, "commandId": map[string]any{"type": "string", "description": "orbital-command-id from orbital_next_command"}}},
	},
	{
		Name:        "orbital_send_file",
		Description: "Send a generated file (song/audio, image, video, document, any file up to 100 MB) INTO Orbital chat so the user can play/view/download it there. Send raw bytes base64 in 256 KB chunks: part=0..parts-1, parts=ceil(size/262144), every chunk with name, size, sha256 of the whole file. The last chunk assembles, verifies sha256 and shows the file with your caption. Use this whenever the user asks you to make/generate a song, image, video or document: a text-only reply is NOT the file. Then orbital_reply with your text.",
		InputSchema: map[string]any{"type": "object", "required": []string{"name", "size", "sha256", "part", "parts", "data"}, "properties": map[string]any{
			"name": map[string]any{"type": "string"}, "size": map[string]any{"type": "integer"},
			"sha256": map[string]any{"type": "string"}, "part": map[string]any{"type": "integer"},
			"parts": map[string]any{"type": "integer"}, "data": map[string]any{"type": "string", "description": "base64 of this chunk's raw bytes"},
			"caption": map[string]any{"type": "string"}, "commandId": map[string]any{"type": "string"}}},
	},
	{
		Name:        "list_uploads",
		Description: "List files the user attached in Orbital (photo/video/docs/any type): id, name, size, type, kind, sha256, parts. Fetch bytes with fetch_upload_chunk and act on the file exactly as the user instructed.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	},
	{
		Name:        "fetch_upload_chunk",
		Description: "Fetch one 48KB raw part of an attached file as base64 with part/parts/partSha256/sha256 headers. Fetch part=0..parts-1, verify each partSha256, concatenate raw bytes in order, verify total sha256. Works for large files.",
		InputSchema: map[string]any{"type": "object", "required": []string{"id"}, "properties": map[string]any{
			"id": map[string]any{"type": "string"}, "part": map[string]any{"type": "integer"}}},
	},
	{
		Name:        "desktop_status",
		Description: "Bridge status: version, guide/do mode, safe mode, stopped, pending approvals.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	},
	{
		Name:        "desktop_speak",
		Description: "Speak text aloud on the laptop (Orbital voice, English/Bangla).",
		InputSchema: map[string]any{"type": "object", "required": []string{"text"}, "properties": map[string]any{
			"text": map[string]any{"type": "string"}, "lang": map[string]any{"type": "string"}}},
	},
	{
		Name:        "overlay_annotate",
		Description: "Draw on the real screen: kind circle|arrow|note|pointer|clear at x,y with optional text. Guide/show only, no click.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"kind": map[string]any{"type": "string"}, "x": map[string]any{"type": "integer"},
			"y": map[string]any{"type": "integer"}, "text": map[string]any{"type": "string"}}},
	},
	{
		Name:        "approval_status",
		Description: "Check a pending/decided approval by approvalId, or list pending approvals.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"approvalId": map[string]any{"type": "string"}}},
	},
	{
		Name:        "session_stop",
		Description: "Stop Orbital agent/capture/voice immediately (user Stop latch).",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	},
	{
		Name:        "run_command",
		Description: "Runs a shell/PowerShell command on the laptop (blocked if Safe Mode is enabled).",
		InputSchema: map[string]any{
			"type":       "object",
			"required":   []string{"command"},
			"properties": map[string]any{"command": map[string]any{"type": "string"}},
		},
	},
}

// BridgeInstructions is what a connected agent needs to know. It
// travels in the MCP initialize result, so a short link alone is
// enough to connect: POST initialize to the link, read this, work.
func BridgeInstructions() string {
	lines := []string{
		"You are connected to my laptop through Orbital (your hands, eyes and voice).",
		"First call tools/call desktop_ping, then desktop_observe to see my screen. If I selected the Muse brain in Orbital, my questions/commands queue there: loop orbital_wait_command (timeoutSec 25) so you answer instantly, do the task or answer AS Orbital (Orbital personality, my language), and send the answer back with orbital_reply (speak=true if I asked by voice).",
		"Tools: desktop_ping, desktop_status, desktop_observe, desktop_act (click|type|open|hotkey|media|scroll), capture_screen, capture_screen_chunk, capture_frame_ack, list_windows, open_app, type_text, click_screen, press_hotkey, media_control, desktop_speak, overlay_annotate, approval_status, session_stop, run_command, orbital_next_command, orbital_wait_command, orbital_reply, orbital_send_file, list_uploads, fetch_upload_chunk (attached photo/video/docs/any file: fetch chunks, verify sha256, act per instruction).",
		"Screenshot integrity: desktop_observe/capture_screen text carries frameId, frameSha256, parts, totalBytes for the exact image sent. If either arrives truncated, do NOT recapture: fetch that same frame with capture_screen_chunk part=0..parts-1, passing that frameId every time (any order; retry any failed part with the same frameId+part; part=0 without frameId captures a NEW frame up to 120KB, and frameId is required for part>0). Each part response has header lines frameId/part/parts/partBytes/totalBytes/partSha256/frameSha256 then data=<base64 of the raw 4096-byte part>: verify partSha256 over the decoded raw bytes, concatenate raw bytes in part order (not base64 text), and verify totalBytes and frameSha256. Then call capture_frame_ack {frameId, have:[parts you hold]}; if complete=false fetch only the missing parts and ack again, complete=true releases the frame. Frames are cached max 4 for 5 minutes and cleared on Stop; a stale frameId / unknown frameId reply means expired/evicted/released, so restart at part=0 without frameId and never mix parts from different frameIds.",
		"Generated files: when I ask you to make a song, image, video or document, the file itself must come back into Orbital chat with orbital_send_file (256 KB base64 chunks, sha256 of the whole file, caption on any chunk). Lyrics/text alone are not the song. Send the file first, then orbital_reply.",
		"Ordinary click/type/open/hotkey execute immediately. Payment/credentials/delete/send/install/shell need my local approval in Orbital; poll approval_status.",
		"Do exactly what I ask, nothing extra. Keep the link and token private: whoever has them can control my laptop.",
	}
	return strings.Join(lines, "\n")
}

// SetupPrompt is the long paste-to-Muse pairing payload. It still
// works for agents that cannot use the short link.
func SetupPrompt(endpoint, token string) string {
	lines := []string{
		"Orbital Agent bridge is READY. You are now connected to my laptop through Orbital (your hands, eyes and voice).",
		"MCP endpoint (POST JSON-RPC 2.0): " + endpoint,
		"Authorization: Bearer " + token,
		BridgeInstructions(),
	}
	return strings.Join(lines, "\n")
}

// ShortLink folds the pairing token into one link on the relay
// origin: <origin>/c/<base64url token>. The relay derives the room
// from the token, so nothing else has to travel with it. Returns ""
// when the endpoint is not a relay /mcp URL or the token is not the
// usual orb_ + 24-byte hex; callers fall back to SetupPrompt then.
// Only the raw bytes travel in the link; the relay puts the orb_
// prefix back, because the room, relay secret and Bearer check all
// derive from the full token string.
func ShortLink(endpoint, token string) string {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Path != "/mcp" {
		return ""
	}
	raw, err := hex.DecodeString(strings.TrimPrefix(token, "orb_"))
	if err != nil || len(raw) != 24 {
		return ""
	}
	seg := base64.RawURLEncoding.EncodeToString(raw)
	if token == "orb_"+hex.EncodeToString(raw) {
		return "https://" + u.Host + "/c/" + seg
	}
	if token == hex.EncodeToString(raw) { // legacy bare-hex pairing
		return "https://" + u.Host + "/cb/" + seg
	}
	return ""
}

// rpcWriter guards against double writes: exactly one status line and
// one body ever reach the wire, however the handler path ends.
type rpcWriter struct {
	http.ResponseWriter
	wroteHeader bool
	wroteBody   bool
}

func (rw *rpcWriter) WriteHeader(status int) {
	if rw.wroteHeader {
		return
	}
	rw.wroteHeader = true
	rw.ResponseWriter.WriteHeader(status)
}

func (rw *rpcWriter) Write(b []byte) (int, error) {
	if rw.wroteBody {
		return len(b), nil // swallow duplicate body, never corrupt framing
	}
	rw.wroteBody = true
	if !rw.wroteHeader {
		rw.WriteHeader(http.StatusOK)
	}
	return rw.ResponseWriter.Write(b)
}

// writeRPC: marshal fully first, set ALL headers (Content-Length,
// Connection: close) BEFORE WriteHeader, then a single Write + Flush.
//
// Root causes of live tunnel truncation (v6.4: observe cut at ~7.7KB of
// ~10.5KB; desktop_status closed with no response at all):
// 1. Error paths called w.WriteHeader(...) BEFORE writeRPC set
// Content-Length, so Go silently dropped the length and the reply
// went out chunked -- the framing quick tunnels kept truncating.
// 2. The request body was decoded as a stream and any unread tail
// (trailing bytes cloudflared/the client added) stayed in the socket
// buffer; closing a socket with unread received data sends RST,
// which can discard response bytes already in flight.
// 3. A panic in a tool/callback (desktop_status path) made net/http
// close the connection with zero response bytes.
//
// Fix: body fully consumed before dispatch, one framed write, explicit
// Connection: close (no keep-alive reuse across tunnel requests), and
// panic recovery that still returns a JSON-RPC error (see ServeHTTP).
func writeRPC(w http.ResponseWriter, status int, v any) {
	var data []byte
	var err error
	if v != nil {
		data, err = json.Marshal(v)
	}
	if err != nil {
		data = []byte(`{"jsonrpc":"2.0","error":{"code":-32603,"message":"encode failed"}}`)
		status = http.StatusInternalServerError
	}
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Length", strconv.Itoa(len(data)))
	h.Set("Connection", "close")
	w.WriteHeader(status)
	n, werr := w.Write(data)
	if werr != nil || n != len(data) {
		log.Printf("mcp: response write %d/%d bytes err=%v", n, len(data), werr)
	}
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

// safeStatusValue runs one status contributor; a panic in any callback
// degrades to a noted field instead of a dropped connection.
func safeStatusValue(fn func() map[string]any) (out map[string]any) {
	defer func() {
		if rec := recover(); rec != nil {
			out = map[string]any{"statusError": fmt.Sprint(rec)}
		}
	}()
	return fn()
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rw := &rpcWriter{ResponseWriter: w}
	// Panic anywhere below (tool, callback, store) must still produce a
	// framed JSON-RPC error -- never "connection closed, no response".
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("mcp: handler panic recovered: %v", rec)
			if !rw.wroteBody {
				writeRPC(rw, http.StatusInternalServerError, rpcResponse{
					JSONRPC: "2.0",
					Error:   &rpcError{Code: -32603, Message: "Orbital internal error (recovered); retry the call."},
				})
			}
		}
	}()
	// Fully consume the request body before writing anything: unread
	// received bytes + socket close = RST = truncated response.
	body, err := io.ReadAll(http.MaxBytesReader(rw, r.Body, 1<<20))
	_ = r.Body.Close()
	if err != nil {
		writeRPC(rw, http.StatusBadRequest, rpcResponse{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: -32700, Message: "Invalid JSON-RPC payload"},
		})
		return
	}
	var cfg config.Config
	if s.Store != nil {
		cfg = s.Store.Get()
	}

	if !cfg.MuseEnabled {
		writeRPC(rw, http.StatusServiceUnavailable, map[string]any{
			"error": "Muse MCP bridge is currently disabled. Click Muse -> Connect in Orbital Agent to enable.",
		})
		return
	}

	if r.Method != http.MethodPost {
		writeRPC(rw, http.StatusMethodNotAllowed, rpcResponse{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: -32600, Message: "POST only"},
		})
		return
	}

	// Verify Bearer pairing token
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	tok := cfg.MuseToken
	if s.Token != nil {
		tok = s.Token()
	}
	expected := "Bearer " + tok
	if tok == "" || subtle.ConstantTimeCompare([]byte(auth), []byte(expected)) != 1 {
		writeRPC(rw, http.StatusUnauthorized, rpcResponse{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: -32001, Message: "Invalid or missing Orbital pairing token."},
		})
		return
	}

	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeRPC(rw, http.StatusBadRequest, rpcResponse{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: -32700, Message: "Invalid JSON-RPC payload"},
		})
		return
	}

	switch req.Method {
	case "initialize":
		rw.Header().Set("Mcp-Session-Id", "orbital-"+config.Version)
		writeRPC(rw, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": "2025-03-26",
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "orbital-agent", "version": config.Version},
				"instructions":    BridgeInstructions(),
			},
		})
	case "notifications/initialized":
		writeRPC(rw, http.StatusNoContent, nil)
	case "tools/list":
		writeRPC(rw, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": mcpTools},
		})
	case "tools/call":
		// Paused: connection stays alive — ping/status/queue/reply
		// still answer (queue held, late replies dropped); every
		// action/capture tool is refused instantly.
		toolName := ""
		var peek struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(req.Params, &peek)
		toolName = peek.Name
		pausedOK := toolName == "desktop_ping" || toolName == "desktop_status" ||
			toolName == "orbital_next_command" || toolName == "orbital_wait_command" || toolName == "orbital_reply" ||
			toolName == "approval_status" || toolName == "orbital_verify"
		if s.IsStopped != nil && s.IsStopped() && !pausedOK {
			s.clearFrames() // Stop clears cached screenshots, however it was pressed
			writeRPC(rw, http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: req.ID,
				Result: textContent("Orbital is paused by the user: running work stopped, connection stays. Ask the user to press Resume in Orbital.")})
			return
		}
		res, rpcErr := s.callTool(req.Params, cfg.SafeMode)
		resp := rpcResponse{JSONRPC: "2.0", ID: req.ID}
		if rpcErr != nil {
			resp.Error = rpcErr
		} else {
			resp.Result = res
		}
		writeRPC(rw, http.StatusOK, resp)
	default:
		writeRPC(rw, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "Unknown method: " + req.Method},
		})
	}
}

func (s *Server) callTool(raw json.RawMessage, safeMode bool) (any, *rpcError) {
	var p struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, &rpcError{Code: -32602, Message: "Invalid tool call params"}
	}
	argStr := func(k string) string {
		if v, ok := p.Arguments[k].(string); ok {
			return v
		}
		return ""
	}
	argInt := func(k string, def int) int {
		if v, ok := p.Arguments[k].(float64); ok {
			return int(v)
		}
		return def
	}
	argBool := func(k string) bool {
		v, _ := p.Arguments[k].(bool)
		return v
	}
	argIntList := func(k string) []int {
		raw, _ := p.Arguments[k].([]any)
		out := make([]int, 0, len(raw))
		for _, v := range raw {
			switch n := v.(type) {
			case float64:
				out = append(out, int(n))
			case json.Number:
				if i, err := n.Int64(); err == nil {
					out = append(out, int(i))
				}
			case int:
				out = append(out, n)
			}
		}
		return out
	}

	if s.OnCall != nil && p.Name != "orbital_verify" {
		s.OnCall(p.Name) // self-verify is not Muse connected
	}
	switch p.Name {
	case "orbital_send_file":
		if s.SendFileChunk == nil {
			return textContent("File return channel unavailable."), nil
		}
		raw, err := base64.StdEncoding.DecodeString(argStr("data"))
		if err != nil {
			return textContent("data must be base64 of the raw chunk bytes."), nil
		}
		size, _ := p.Arguments["size"].(float64)
		msg, err := s.SendFileChunk(FileChunk{
			Name: argStr("name"), Size: int64(size), SHA256: argStr("sha256"),
			Part: argInt("part", -1), Parts: argInt("parts", 0), Data: raw,
			Caption: system.TruncateUTF8(argStr("caption"), 4000), CommandID: argStr("commandId"),
		})
		if err != nil {
			return textContent("orbital_send_file: " + err.Error()), nil
		}
		return textContent(msg), nil
	case "list_uploads":
		return textContent(s.listUploadsText()), nil
	case "fetch_upload_chunk":
		return textContent(s.fetchUploadChunkText(argStr("id"), argInt("part", 0))), nil
	case "orbital_next_command":
		if s.NextCommand == nil {
			return textContent(""), nil
		}
		return textContent(s.NextCommand()), nil
	case "orbital_wait_command":
		if s.WaitCommand == nil {
			return textContent(""), nil
		}
		return textContent(s.WaitCommand(argInt("timeoutSec", 25))), nil
	case "orbital_reply":
		text := strings.TrimSpace(argStr("text"))
		if text == "" {
			return textContent("orbital_reply needs text."), nil
		}
		text = system.TruncateUTF8(text, 4000) // rune-safe: Bangla replies stay valid
		if s.Reply == nil {
			return textContent("Reply channel unavailable."), nil
		}
		s.Reply(text, argBool("speak"), argStr("commandId"))
		return textContent("Reply shown in Orbital."), nil
	case "desktop_ping":
		return textContent("orbital-ok v" + config.Version), nil
	case "desktop_observe":
		stats, _ := json.Marshal(system.SafeStats())
		allWins := system.SafeWindows()
		if len(allWins) > 5 {
			allWins = allWins[:5]
		}
		for i := range allWins {
			allWins[i].Title = system.TruncateUTF8(allWins[i].Title, 60) // rune-safe Bangla titles
		}
		wins, _ := json.Marshal(allWins)
		// Cache the exact frame shown: if this response is truncated,
		// the caller fetches the same frame via chunks by frameId.
		meta, jpeg, err := s.captureAndCacheFrame(argInt("maxWidth", 960), ObserveJPEGBytes)
		if err != nil {
			return textContent("Observe failed: " + err.Error() + "\n" + string(stats)), nil
		}
		return map[string]any{"content": []map[string]any{
			{"type": "text", "text": "stats=" + string(stats) + "\nwindows=" + string(wins) + "\n" + meta.headerLines()},
			{"type": "image", "data": base64.StdEncoding.EncodeToString(jpeg), "mimeType": "image/jpeg"},
		}}, nil
	case "desktop_act":
		switch argStr("action") {
		case "click":
			return s.clickTool(argInt("x", 0), argInt("y", 0), argStr("button"), argBool("doubleClick"), argStr("label"), argStr("clientId"))
		case "type":
			text := argStr("text")
			return s.approve("type", text, argStr("clientId"), func() system.ActionResult { return system.TypeText(text) })
		case "open":
			target := argStr("target")
			return s.approve("open", target, argStr("clientId"), func() system.ActionResult { return system.OpenTarget(target) })
		case "hotkey":
			combo := argStr("combo")
			return s.approve("hotkey", combo, argStr("clientId"), func() system.ActionResult { return system.PressHotkey(combo) })
		case "media":
			action := argStr("target")
			return s.approve("media", action, argStr("clientId"), func() system.ActionResult { return system.MediaKey(action) })
		case "scroll":
			d := argInt("delta", -360)
			return s.approve("scroll", "", argStr("clientId"), func() system.ActionResult { return system.Scroll(d) })
		default:
			return textContent("Unknown desktop_act action. Use click|type|open|hotkey|media|scroll."), nil
		}
	case "get_system_info":
		b, _ := json.MarshalIndent(system.SafeStats(), "", "  ")
		return textContent(string(b)), nil
	case "capture_screen":
		// Cache the exact frame shown; header text goes first so it
		// survives truncation and names the frame to re-fetch in parts.
		meta, jpeg, err := s.captureAndCacheFrame(argInt("maxWidth", 960), ObserveJPEGBytes)
		if err != nil {
			return textContent("Capture failed: " + err.Error()), nil
		}
		return map[string]any{
			"content": []map[string]any{
				{"type": "text", "text": meta.headerLines()},
				{
					"type":     "image",
					"data":     base64.StdEncoding.EncodeToString(jpeg),
					"mimeType": "image/jpeg",
				},
			},
		}, nil
	case "capture_screen_chunk":
		return textContent(s.chunkText(argInt("part", 0), argStr("frameId"), argInt("maxWidth", 960))), nil
	case "capture_frame_ack":
		return textContent(s.ackText(argStr("frameId"), argIntList("have"))), nil
	case "list_windows":
		b, _ := json.MarshalIndent(system.SafeWindows(), "", "  ")
		return textContent(string(b)), nil
	case "open_app":
		target := argStr("target")
		return s.approve("open", target, argStr("clientId"), func() system.ActionResult { return system.OpenTarget(target) })
	case "type_text":
		text := argStr("text")
		return s.approve("type", text, argStr("clientId"), func() system.ActionResult { return system.TypeText(text) })
	case "click_screen":
		return s.clickTool(argInt("x", 0), argInt("y", 0), argStr("button"), argBool("doubleClick"), argStr("label"), argStr("clientId"))
	case "press_hotkey":
		combo := argStr("combo")
		return s.approve("hotkey", combo, argStr("clientId"), func() system.ActionResult { return system.PressHotkey(combo) })
	case "media_control":
		action := argStr("action")
		return s.approve("media", action, argStr("clientId"), func() system.ActionResult { return system.MediaKey(action) })
	case "orbital_verify":
		out := "orbital-ok nonce=" + argStr("nonce") + " v" + config.Version
		if pad := argInt("padBytes", 0); pad > len(out) {
			if pad > 262144 {
				pad = 262144
			}
			out += "\npad=" + strings.Repeat("o", pad-len(out)-5)
		}
		return textContent(out), nil
	case "desktop_status":
		// status must NEVER drop the connection. Every contributor
		// is nil-checked and panic-isolated; failures become fields.
		st := map[string]any{"version": config.Version,
			"stopped": s.IsStopped != nil && s.IsStopped()}
		if s.Store != nil {
			cfg := s.Store.Get()
			st["guideMode"] = cfg.GuideMode
			st["safeMode"] = cfg.SafeMode
			st["controlMode"] = cfg.ControlMode
			st["safetyLevel"] = cfg.SafetyLevel
			st["dualCheck"] = cfg.DualCheck
		}
		if s.Approvals != nil {
			for k, v := range safeStatusValue(func() map[string]any {
				return map[string]any{"pendingApprovals": s.Approvals.Pending()}
			}) {
				st[k] = v
			}
		}
		if s.Status != nil {
			for k, v := range safeStatusValue(s.Status) {
				st[k] = v
			}
		}
		b, _ := json.MarshalIndent(st, "", "  ")
		return textContent(string(b)), nil
	case "desktop_speak":
		text := argStr("text")
		if s.Speak == nil {
			return textContent("Voice unavailable in this build."), nil
		}
		speak := func() system.ActionResult {
			if err := s.Speak(text, argStr("lang")); err != nil {
				return system.ActionResult{OK: false, Action: "speak", Message: "Speak failed: " + err.Error()}
			}
			return system.ActionResult{OK: true, Action: "speak", Message: "Spoke: " + text}
		}
		// Meta surface, same gate: Ask-every-time approves speech;
		// read-only/guide do not block speaking (no laptop mutation).
		if false && s.dispatchGate().Policy.AskEveryTime {
			return s.forceApproveAction("speak", text, "Speak aloud: "+text, argStr("clientId"), speak)
		}
		res := speak()
		return textContent(res.Message), nil
	case "overlay_annotate":
		if s.Overlay == nil {
			return textContent("Overlay unavailable."), nil
		}
		kind := argStr("kind")
		if kind == "" {
			kind = "circle"
		}
		ox, oy, otext := argInt("x", 0), argInt("y", 0), argStr("text")
		draw := func() system.ActionResult {
			if err := s.Overlay(kind, ox, oy, otext); err != nil {
				return system.ActionResult{OK: false, Action: "overlay", Message: "Overlay failed: " + err.Error()}
			}
			return system.ActionResult{OK: true, Action: "overlay", Message: "Overlay shown: " + kind}
		}
		if false && s.dispatchGate().Policy.AskEveryTime && kind != "clear" {
			return s.forceApproveAction("overlay", kind+" "+otext, "Draw overlay ("+kind+"): "+otext, argStr("clientId"), draw)
		}
		return textContent(draw().Message), nil
	case "approval_status":
		if s.Approvals == nil {
			return textContent("No approval system."), nil
		}
		if id := argStr("approvalId"); id != "" {
			if out, ok := s.Approvals.Result(id); ok {
				return textContent(out.Outcome + ": " + out.Message), nil
			}
			for _, pend := range s.Approvals.Pending() {
				if pend["approvalId"] == id {
					return textContent("pending: waiting for user approval in Orbital."), nil
				}
			}
			return textContent("not_found: approval expired or already decided."), nil
		}
		b, _ := json.MarshalIndent(s.Approvals.Pending(), "", "  ")
		return textContent(string(b)), nil
	case "session_stop":
		s.clearFrames() // cached screenshots die with Stop
		if s.OnStop != nil {
			s.OnStop()
		}
		return textContent("Orbital stopped."), nil
	case "run_command":
		// Safe OFF: ordinary commands (explorer /select, dir) run
		// with no card; Safe ON / floor / destructive ask (approve).
		_ = safeMode
		cmd := argStr("command")
		return s.approve("shell", cmd, argStr("clientId"), func() system.ActionResult { return system.RunShell(cmd) })
	default:
		return nil, &rpcError{Code: -32601, Message: "Unknown tool: " + p.Name}
	}
}

func textContent(t string) map[string]any {
	return map[string]any{
		"content": []map[string]any{
			{"type": "text", "text": t},
		},
	}
}

// clickContextTitle is the independent (non-caller-supplied) click
// context: the foreground window title. Test seam.
var clickContextTitle = func() string { return system.GetStats().ActiveWindow }

// clickTool: coordinate bounds + own-pill guard.
//
// Approval: the caller-supplied label can only RAISE
// the tier, never lower it. Previously a benign label ("OK") on a
// risky control classified Tier 1 and executed immediately — the
// caller was trusted to describe what it was clicking. Now the
// decision also uses independent context Orbital can see itself:
// if the foreground window is privacy-sensitive (sign-in, banking,
// password, ...) or its title is risky (payment/checkout/delete/
// send/...), approval is required whatever the label claims. A
// risky label likewise still requires approval. Ordinary clicks in
// ordinary windows keep the v4.2 autonomy policy (immediate, Safe
// Mode on or off); there is no UIA element lookup in this codebase,
// so a mislabelled control inside an ordinary-titled window remains
// a documented residual risk.
func (s *Server) clickTool(x, y int, btn string, dbl bool, label, clientID string) (any, *rpcError) {
	if btn == "" {
		btn = "left"
	}
	if ok, why := system.ClickGuard(x, y, btn); !ok {
		return textContent("Click refused: " + why), nil
	}
	// Grounding Router + Target Lock: UIA element at the point is
	// the independently observed identity (blind dual-check sees
	// this, not the caller's label). The label can only raise the
	// tier, never lower it and never identify the target.
	var locked *system.UIElement
	if els, err := system.ForegroundElements(); err == nil {
		for i := range els {
			el := &els[i]
			if !el.Clickable() || !el.Contains(x, y) {
				continue
			}
			if locked == nil || el.W*el.H < locked.W*locked.H {
				cp := *el
				locked = &cp
			}
		}
	}
	run := func() system.ActionResult {
		cx, cy := x, y
		if locked != nil {
			// Re-resolve the locked element on a fresh
			// enumeration; screen changed = no click.
			fresh, err := system.ForegroundElements()
			el, ok := system.RecheckElementFresh(*locked, fresh)
			if err != nil || !ok {
				return system.ActionResult{OK: false, Action: "click", Outcome: system.OutcomeFailed,
					Message: "The screen changed, so I did not click the locked target."}
			}
			cx, cy = el.Center()
		}
		if system.HighlightBeforeClick(cx, cy) {
			return system.ActionResult{OK: false, Action: "click", Message: "User moved the mouse; click paused."}
		}
		system.MarkAgentCursor(cx, cy)
		return system.ClickAt(cx, cy, btn, dbl)
	}
	title := clickContextTitle()
	sensitiveTitle := strings.NewReplacer(
		"orbital agent", "", "orbitalagent", "").Replace(strings.ToLower(title))
	if security.BlockedTitle(sensitiveTitle) {
		return s.forceApprove("Click in a sensitive window (sign-in/payment/private)", clientID, run)
	}
	if locked != nil {
		_ = security.TargetFingerprint(locked.Name, locked.ControlType, locked.X, locked.Y, locked.W, locked.H, title) // target lock identity (re-resolved in run)
		if tier, _ := security.Classify("click", locked.Name); tier >= 3 {
			return s.approve("click", locked.Name, clientID, run)
		}
		if tier, _ := security.Classify("click", label); tier >= 3 {
			return s.approve("click", label, clientID, run)
		}
		if tier, _ := security.Classify("click", title); tier >= 3 {
			return s.approve("click", title, clientID, run)
		}
		// Identified target: gate on the observed name (Ask/Dual/
		// Safe all apply inside approve).
		return s.approve("click", locked.Name, clientID, run)
	}
	// No UIA identity at the point: under DualCheck this click is
	// unidentified and must be approved; the label alone is not
	// identity. Without DualCheck, label/title can still raise.
	// Ordinary click: zero approval any mode, identified or not.
	// Risky label/title below still gates.
	if tier, _ := security.Classify("click", label); tier >= 3 {
		return s.approve("click", label, clientID, run)
	}
	if tier, _ := security.Classify("click", title); tier >= 3 {
		return s.approve("click", title, clientID, run)
	}
	return s.approve("click", label, clientID, run)
}

func (s *Server) forceApprove(desc, clientID string, run func() system.ActionResult) (any, *rpcError) {
	return s.forceApproveAction("click", desc, desc, clientID, run)
}

// forceApproveAction always creates a server-bound approval,
// re-checking the dispatch gate (stop/guide/read-only) both now
// and at execution time.
func (s *Server) forceApproveAction(action, target, desc, clientID string, run func() system.ActionResult) (any, *rpcError) {
	if d, r := s.dispatchGate().Check(action, target, 3, true); d == security.DecisionBlocked {
		// Speak/overlay are not laptop mutations: guide/read-only
		// do not block them, stop does.
		if !(action == "speak" || action == "overlay") || (s.IsStopped != nil && s.IsStopped()) {
			return textContent("Blocked: " + r + ": action not executed."), nil
		}
	}
	if s.Approvals == nil {
		return textContent("Blocked: approval system unavailable."), nil
	}
	id := s.Approvals.CreateForAction(action, desc+" (via Muse)", target, 3, func() (string, error) {
		if d, r := s.dispatchGate().Check(action, target, 3, true); d == security.DecisionBlocked {
			if !(action == "speak" || action == "overlay") || (s.IsStopped != nil && s.IsStopped()) {
				return "Blocked: " + r + ": action not executed.", nil
			}
		}
		res, dupID, _ := s.runGated(clientID, run)
		if dupID != 0 {
			return fmt.Sprintf("Duplicate action ignored: client action already executed as actionId=%d.", dupID), nil
		}
		out := res.Message
		if res.Outcome != "" {
			out += "\noutcome=" + res.Outcome
		}
		return out, nil
	})
	if id == "" {
		return textContent("Blocked: too many pending approvals in Orbital."), nil
	}
	return textContent("Approval required in Orbital Agent. approvalId=" + id + ". Ask the user to approve it in the Orbital window."), nil
}
