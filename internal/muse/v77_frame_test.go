package muse

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"orbital-agent/internal/config"
	"orbital-agent/internal/security"
	"orbital-agent/internal/system"
)

// v7.7 screenshot integrity: multi-frame store, chunk v2 with raw
// 4096-byte parts + SHA-256 verification, retry/resume via ack, and
// observe/capture frames re-fetchable by frameId without recapture.

func v77Bytes(n int, seed byte) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(int(seed) + i*31 + i>>3)
	}
	return b
}

func v77SHA(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// v77StubCapture replaces the capture seam; gen(call, budget) returns
// the JPEG bytes for that capture. Returns a pointer to the call count.
func v77StubCapture(t *testing.T, gen func(call, budget int) []byte) *int {
	t.Helper()
	calls := 0
	orig := captureCompact
	captureCompact = func(maxWidth, maxBytes int) (*system.ScreenFrame, error) {
		calls++
		return &system.ScreenFrame{JPEG: gen(calls, maxBytes)}, nil
	}
	t.Cleanup(func() { captureCompact = orig })
	return &calls
}

func mustTempDir() string {
	d, err := os.MkdirTemp("", "orbital-v77-test")
	if err != nil {
		panic(err)
	}
	return d
}

func v77Server() *Server {
	return &Server{Store: config.NewStoreAt(mustTempDir()), Approvals: security.NewApprovals(),
		Token: func() string { return "tok" }}
}

// v77Content returns the raw content blocks of a tool result.
func v77Content(t *testing.T, s *Server, name string, args map[string]any) []map[string]any {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"name": name, "arguments": args})
	res, rpcErr := s.callTool(raw, false)
	if rpcErr != nil {
		t.Fatal(rpcErr.Message)
	}
	m, ok := res.(map[string]any)
	if !ok {
		t.Fatalf("%s result type %T", name, res)
	}
	content, ok := m["content"].([]map[string]any)
	if !ok || len(content) == 0 {
		t.Fatalf("%s content %v", name, m["content"])
	}
	return content
}

func v77Text(t *testing.T, s *Server, name string, args map[string]any) string {
	t.Helper()
	for _, c := range v77Content(t, s, name, args) {
		if c["type"] == "text" {
			text, _ := c["text"].(string)
			return text
		}
	}
	t.Fatalf("%s has no text content", name)
	return ""
}

func v77Header(text string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			out[k] = v
		}
	}
	return out
}

// v77FetchPart fetches one part and verifies its full header + hashes
// against the expected whole frame, returning the raw part bytes.
func v77FetchPart(t *testing.T, s *Server, frameID string, part int, whole []byte) []byte {
	t.Helper()
	text := v77Text(t, s, "capture_screen_chunk",
		map[string]any{"part": part, "frameId": frameID})
	h := v77Header(text)
	parts := frameParts(len(whole))
	lo, hi := part*FrameChunkRawBytes, min((part+1)*FrameChunkRawBytes, len(whole))
	want := whole[lo:hi]
	for k, v := range map[string]string{
		"frameId": frameID, "part": strconv.Itoa(part), "parts": strconv.Itoa(parts),
		"partBytes": strconv.Itoa(len(want)), "totalBytes": strconv.Itoa(len(whole)),
		"partSha256": v77SHA(want), "frameSha256": v77SHA(whole),
	} {
		if h[k] != v {
			t.Fatalf("part %d header %s=%q want %q\n%s", part, k, h[k], v, text[:min(300, len(text))])
		}
	}
	raw, err := base64.StdEncoding.DecodeString(h["data"])
	if err != nil {
		t.Fatalf("part %d data not base64: %v", part, err)
	}
	if !bytes.Equal(raw, want) {
		t.Fatalf("part %d raw bytes differ (%d vs %d)", part, len(raw), len(want))
	}
	if v77SHA(raw) != h["partSha256"] {
		t.Fatalf("part %d partSha256 does not verify", part)
	}
	return raw
}

func TestV77ChunkReassemblyAndHash(t *testing.T) {
	whole := v77Bytes(10_000, 7) // 4096+4096+1808 = 3 parts
	budgets := []int{}
	calls := v77StubCapture(t, func(call, budget int) []byte {
		budgets = append(budgets, budget)
		return whole
	})
	s := v77Server()

	first := v77Text(t, s, "capture_screen_chunk", map[string]any{"part": 0})
	h := v77Header(first)
	frameID := h["frameId"]
	if frameID == "" || h["parts"] != "3" || h["totalBytes"] != "10000" ||
		h["frameSha256"] != v77SHA(whole) {
		t.Fatalf("part=0 header: %s", first[:min(300, len(first))])
	}
	if len(budgets) != 1 || budgets[0] != FrameChunkJPEGBytes || FrameChunkJPEGBytes != 120_000 {
		t.Fatalf("chunk capture budget %v want [120000]", budgets)
	}
	// Header line order is the protocol order.
	lines := strings.Split(first, "\n")
	for i, k := range []string{"frameId", "part", "parts", "partBytes", "totalBytes", "partSha256", "frameSha256", "data"} {
		if !strings.HasPrefix(lines[i], k+"=") {
			t.Fatalf("line %d = %q want %s=...", i, lines[i][:min(40, len(lines[i]))], k)
		}
	}

	// Any order, including part=0 again with frameId (no recapture).
	got := map[int][]byte{}
	for _, part := range []int{2, 0, 1} {
		got[part] = v77FetchPart(t, s, frameID, part, whole)
	}
	joined := append(append(got[0], got[1]...), got[2]...)
	if !bytes.Equal(joined, whole) || v77SHA(joined) != h["frameSha256"] {
		t.Fatal("reassembled frame != captured frame / frameSha256 mismatch")
	}
	if *calls != 1 {
		t.Fatalf("parts with frameId must not recapture, calls=%d", *calls)
	}
	// Idempotent: same part again, byte-identical response.
	again := v77Text(t, s, "capture_screen_chunk", map[string]any{"part": 1, "frameId": frameID})
	once := v77Text(t, s, "capture_screen_chunk", map[string]any{"part": 1, "frameId": frameID})
	if again != once {
		t.Fatal("part retry must be idempotent")
	}
}

func TestV77RetryFailedPart(t *testing.T) {
	whole := v77Bytes(9_000, 3)
	calls := v77StubCapture(t, func(call, budget int) []byte { return whole })
	s := v77Server()
	frameID := v77Header(v77Text(t, s, "capture_screen_chunk",
		map[string]any{"part": 0}))["frameId"]

	// Caller gets parts 0 and 2, but part 1 arrives corrupted:
	// partSha256 catches it, so only part 1 is retried.
	_ = v77FetchPart(t, s, frameID, 0, whole)
	_ = v77FetchPart(t, s, frameID, 2, whole)
	corrupt := v77FetchPart(t, s, frameID, 1, whole)
	corrupt[0] ^= 0xff
	if v77SHA(corrupt) == v77SHA(whole[FrameChunkRawBytes:2*FrameChunkRawBytes]) {
		t.Fatal("corruption must break partSha256")
	}
	retried := v77FetchPart(t, s, frameID, 1, whole)
	if !bytes.Equal(retried, whole[FrameChunkRawBytes:2*FrameChunkRawBytes]) {
		t.Fatal("retried part differs")
	}
	if *calls != 1 {
		t.Fatalf("retry must serve the same frame, calls=%d", *calls)
	}
}

func TestV77AckMissingResumeAndRelease(t *testing.T) {
	whole := v77Bytes(10_000, 11) // 3 parts
	v77StubCapture(t, func(call, budget int) []byte { return whole })
	s := v77Server()
	frameID := v77Header(v77Text(t, s, "capture_screen_chunk",
		map[string]any{"part": 0}))["frameId"]

	// Unknown frame ack is an explicit error.
	if got := v77Text(t, s, "capture_frame_ack",
		map[string]any{"frameId": "frame-nope", "have": []int{0}}); !strings.Contains(got, "unknown frameId") {
		t.Fatalf("unknown ack: %s", got)
	}
	if got := v77Text(t, s, "capture_frame_ack",
		map[string]any{"have": []int{0}}); !strings.Contains(got, "unknown frameId") {
		t.Fatalf("ack without frameId: %s", got)
	}

	// Partial ack (with duplicate/out-of-range noise): missing=[1],
	// frame stays cached for the resume fetch.
	ack := v77Text(t, s, "capture_frame_ack",
		map[string]any{"frameId": frameID, "have": []int{0, 2, 2, 99, -1}})
	h := v77Header(ack)
	if h["missing"] != "[1]" || h["complete"] != "false" || h["parts"] != "3" ||
		h["frameSha256"] != v77SHA(whole) {
		t.Fatalf("partial ack: %s", ack)
	}
	_ = v77FetchPart(t, s, frameID, 1, whole) // resume only the missing part

	// Complete ack releases the frame: chunks go stale, ack unknown.
	ack = v77Text(t, s, "capture_frame_ack",
		map[string]any{"frameId": frameID, "have": []int{2, 0, 1}})
	h = v77Header(ack)
	if h["missing"] != "[]" || h["complete"] != "true" || h["released"] != "true" {
		t.Fatalf("complete ack: %s", ack)
	}
	if got := v77Text(t, s, "capture_screen_chunk",
		map[string]any{"part": 1, "frameId": frameID}); !strings.Contains(got, "stale frameId") {
		t.Fatalf("released frame chunk must be stale: %s", got)
	}
	if got := v77Text(t, s, "capture_frame_ack",
		map[string]any{"frameId": frameID, "have": []int{0, 1, 2}}); !strings.Contains(got, "unknown frameId") {
		t.Fatalf("released frame ack must be unknown: %s", got)
	}
	if s.frames.len() != 0 {
		t.Fatalf("store must be empty after release, len=%d", s.frames.len())
	}
}

func TestV77StaleFrameErrors(t *testing.T) {
	whole := v77Bytes(5_000, 5)
	calls := v77StubCapture(t, func(call, budget int) []byte { return whole })
	s := v77Server()
	frameID := v77Header(v77Text(t, s, "capture_screen_chunk",
		map[string]any{"part": 0}))["frameId"]

	cases := map[string]map[string]any{
		"part>0 no frameId": {"part": 1},
		"unknown frameId":   {"part": 1, "frameId": "frame-other"},
		"part=0 unknown id": {"part": 0, "frameId": "frame-other"},
		"negative part":     {"part": -1, "frameId": frameID},
		"part out of range": {"part": 99, "frameId": frameID},
		"part == parts":     {"part": 2, "frameId": frameID},
	}
	for name, args := range cases {
		got := v77Text(t, s, "capture_screen_chunk", args)
		if strings.Contains(name, "range") || strings.Contains(name, "negative") || strings.Contains(name, "==") {
			if !strings.Contains(got, "part out of range") {
				t.Fatalf("%s: %s", name, got)
			}
		} else if !strings.Contains(got, "stale frameId") {
			t.Fatalf("%s must be explicit stale error: %s", name, got)
		}
	}
	if *calls != 1 {
		t.Fatalf("stale/out-of-range must never silently recapture, calls=%d", *calls)
	}
	// Errors above must not destroy the good frame.
	_ = v77FetchPart(t, s, frameID, 1, whole)

	// Expired past the 5m TTL: stale, and pruned from the store.
	s.frames.mu.Lock()
	s.frames.frames[frameID].created = time.Now().Add(-FrameStoreTTL - time.Second)
	s.frames.mu.Unlock()
	if got := v77Text(t, s, "capture_screen_chunk",
		map[string]any{"part": 1, "frameId": frameID}); !strings.Contains(got, "stale frameId") {
		t.Fatalf("expired frame must be stale: %s", got)
	}
	if s.frames.len() != 0 {
		t.Fatalf("expired frame must be pruned, len=%d", s.frames.len())
	}
	if FrameStoreTTL != 5*time.Minute || FrameStoreMaxFrames != 4 || FrameChunkRawBytes != 4096 {
		t.Fatalf("constants TTL=%v max=%d raw=%d", FrameStoreTTL, FrameStoreMaxFrames, FrameChunkRawBytes)
	}
}

func TestV77MultiFrameIsolationAndEviction(t *testing.T) {
	// Each capture is a distinct frame (different seed + size).
	frames := [][]byte{
		v77Bytes(5_000, 1), v77Bytes(6_000, 2), v77Bytes(7_000, 3),
		v77Bytes(8_000, 4), v77Bytes(9_000, 5),
	}
	v77StubCapture(t, func(call, budget int) []byte { return frames[call-1] })
	s := v77Server()
	ids := make([]string, len(frames))
	for i := range frames {
		ids[i] = v77Header(v77Text(t, s, "capture_screen_chunk",
			map[string]any{"part": 0}))["frameId"]
		if ids[i] == "" {
			t.Fatalf("capture %d no frameId", i)
		}
		if i == 1 {
			// Multi-frame: frame 0 is still alive after frame 1, and
			// its parts are its own bytes, not frame 1's.
			_ = v77FetchPart(t, s, ids[0], 1, frames[0])
			_ = v77FetchPart(t, s, ids[1], 1, frames[1])
			if v77SHA(frames[0]) == v77SHA(frames[1]) {
				t.Fatal("test frames must differ")
			}
		}
	}
	// 5 captures, max 4 kept: the oldest is evicted (stale), the
	// newest four remain fetchable and isolated.
	if s.frames.len() != FrameStoreMaxFrames {
		t.Fatalf("store len=%d want %d", s.frames.len(), FrameStoreMaxFrames)
	}
	if got := v77Text(t, s, "capture_screen_chunk",
		map[string]any{"part": 1, "frameId": ids[0]}); !strings.Contains(got, "stale frameId") {
		t.Fatalf("evicted oldest frame must be stale: %s", got)
	}
	for i := 1; i < len(frames); i++ {
		_ = v77FetchPart(t, s, ids[i], 1, frames[i])
	}
}

func TestV77ObserveAndCaptureFrameMatchesChunks(t *testing.T) {
	observeFrame := v77Bytes(8_500, 21) // 3 parts at 4096 raw
	captureFrame := v77Bytes(4_500, 22) // 2 parts
	calls := v77StubCapture(t, func(call, budget int) []byte {
		if call == 1 {
			return observeFrame
		}
		return captureFrame
	})
	s := v77Server()

	// desktop_observe: header names the exact image sent.
	content := v77Content(t, s, "desktop_observe", nil)
	var text, image string
	for _, c := range content {
		switch c["type"] {
		case "text":
			text, _ = c["text"].(string)
		case "image":
			image, _ = c["data"].(string)
		}
	}
	h := v77Header(text)
	if !strings.Contains(text, "stats=") || h["frameId"] == "" ||
		h["frameSha256"] != v77SHA(observeFrame) || h["parts"] != "3" ||
		h["totalBytes"] != strconv.Itoa(len(observeFrame)) {
		t.Fatalf("observe header: %s", text[:min(400, len(text))])
	}
	imgRaw, err := base64.StdEncoding.DecodeString(image)
	if err != nil || !bytes.Equal(imgRaw, observeFrame) {
		t.Fatalf("observe image != captured frame err=%v", err)
	}
	// Truncated caller re-fetches the SAME frame in parts: no recapture.
	var joined []byte
	for part := 0; part < 3; part++ {
		joined = append(joined, v77FetchPart(t, s, h["frameId"], part, observeFrame)...)
	}
	if !bytes.Equal(joined, observeFrame) || *calls != 1 {
		t.Fatalf("observe chunks mismatch or recaptured calls=%d", *calls)
	}

	// capture_screen: same contract, distinct new frame.
	content = v77Content(t, s, "capture_screen", nil)
	text, image = "", ""
	for _, c := range content {
		switch c["type"] {
		case "text":
			text, _ = c["text"].(string)
		case "image":
			image, _ = c["data"].(string)
		}
	}
	h2 := v77Header(text)
	if h2["frameId"] == "" || h2["frameId"] == h["frameId"] ||
		h2["frameSha256"] != v77SHA(captureFrame) || h2["parts"] != "2" ||
		h2["totalBytes"] != strconv.Itoa(len(captureFrame)) {
		t.Fatalf("capture_screen header: %s", text)
	}
	imgRaw, err = base64.StdEncoding.DecodeString(image)
	if err != nil || !bytes.Equal(imgRaw, captureFrame) {
		t.Fatalf("capture_screen image != captured frame err=%v", err)
	}
	joined = nil
	for part := 0; part < 2; part++ {
		joined = append(joined, v77FetchPart(t, s, h2["frameId"], part, captureFrame)...)
	}
	if !bytes.Equal(joined, captureFrame) || *calls != 2 {
		t.Fatalf("capture_screen chunks mismatch or recaptured calls=%d", *calls)
	}
	// The observe frame is still cached alongside (multi-frame).
	_ = v77FetchPart(t, s, h["frameId"], 2, observeFrame)
}

func TestV77StopClearsFrames(t *testing.T) {
	whole := v77Bytes(5_000, 9)
	v77StubCapture(t, func(call, budget int) []byte { return whole })
	s := v77Server()
	frameID := v77Header(v77Text(t, s, "capture_screen_chunk",
		map[string]any{"part": 0}))["frameId"]
	if got := v77Text(t, s, "session_stop", nil); !strings.Contains(got, "stopped") {
		t.Fatalf("session_stop: %s", got)
	}
	if s.frames.len() != 0 {
		t.Fatalf("Stop must clear frames, len=%d", s.frames.len())
	}
	if got := v77Text(t, s, "capture_screen_chunk",
		map[string]any{"part": 1, "frameId": frameID}); !strings.Contains(got, "stale frameId") {
		t.Fatalf("chunk after Stop must be stale: %s", got)
	}
	if got := v77Text(t, s, "capture_frame_ack",
		map[string]any{"frameId": frameID, "have": []int{0, 1}}); !strings.Contains(got, "unknown frameId") {
		t.Fatalf("ack after Stop must be unknown: %s", got)
	}

	// Stop pressed in Orbital (IsStopped latch, not session_stop):
	// the next tools/call is refused as before AND clears the store.
	s2 := v77Server()
	_, _ = s2.Store.Update(func(c *config.Config) { c.MuseEnabled = true })
	frameID2 := v77Header(v77Text(t, s2, "capture_screen_chunk",
		map[string]any{"part": 0}))["frameId"]
	s2.IsStopped = func() bool { return true }
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"capture_screen_chunk","arguments":{"part":1,"frameId":"`+frameID2+`"}}}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	s2.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "paused by the user") {
		t.Fatalf("stopped gate must refuse as before: %s", rec.Body.String())
	}
	if s2.frames.len() != 0 {
		t.Fatalf("observed Stop must clear frames, len=%d", s2.frames.len())
	}
}

func TestV77ToolDescriptionsAndSetupPrompt(t *testing.T) {
	names := strings.Join(ToolNames(), ",")
	if !strings.Contains(names, "capture_frame_ack") {
		t.Fatalf("capture_frame_ack missing from tools: %s", names)
	}
	desc := map[string]string{}
	for _, tool := range mcpTools {
		desc[tool.Name] = tool.Description
	}
	for tool, wants := range map[string][]string{
		"desktop_observe":      {"frameId", "frameSha256", "capture_screen_chunk", "capture_frame_ack"},
		"capture_screen":       {"frameId", "frameSha256", "capture_screen_chunk", "capture_frame_ack"},
		"capture_screen_chunk": {"120KB", "4096", "partSha256", "frameSha256", "partBytes", "totalBytes", "idempotent", "frameId is required for part>0", "Stale/unknown/expired", "capture_frame_ack"},
		"capture_frame_ack":    {"missing", "complete", "releases", "Unknown/stale frameId"},
	} {
		for _, want := range wants {
			if !strings.Contains(desc[tool], want) {
				t.Fatalf("%s description missing %q: %s", tool, want, desc[tool])
			}
		}
	}
	prompt := SetupPrompt("https://x.example/mcp", "tok")
	for _, want := range []string{
		"capture_screen_chunk", "capture_frame_ack", "frameId", "frameSha256",
		"partSha256", "totalBytes", "missing", "complete=false", "complete=true",
		"stale frameId", "unknown frameId", "retry", "do NOT recapture",
		"never mix parts from different frameIds",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("SetupPrompt missing %q", want)
		}
	}
	// Ack schema: frameId + have[] required.
	for _, tool := range mcpTools {
		if tool.Name == "capture_frame_ack" {
			schema := fmt.Sprint(tool.InputSchema)
			if !strings.Contains(schema, "frameId") || !strings.Contains(schema, "have") {
				t.Fatalf("ack schema: %s", schema)
			}
		}
	}
}
