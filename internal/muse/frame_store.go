package muse

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"orbital-agent/internal/system"
)

// v7.7 screenshot integrity: multi-frame store + chunk protocol v2.
//
// The tunnel can truncate a large response mid-flight, so a screenshot
// is only trustworthy when the caller can prove it holds every byte:
//   - Every captured frame (desktop_observe, capture_screen, and
//     capture_screen_chunk part=0 without a frameId) is cached here
//     under a frameId with its SHA-256, part count and total size.
//   - capture_screen_chunk splits the RAW JPEG bytes into
//     FrameChunkRawBytes parts; each part response carries
//     partSha256 (over the raw part bytes) and frameSha256 (over the
//     whole JPEG), so a truncated/corrupted part is detected and can
//     be retried idempotently, in any order, against the same frame.
//   - capture_frame_ack reports which parts the caller is still
//     missing; a complete ack releases the frame.
//
// At most FrameStoreMaxFrames frames are kept (oldest evicted first),
// each for FrameStoreTTL from capture (access does not extend it),
// and Stop clears the store. An unknown/expired/evicted/released
// frameId is an explicit stale/unknown error -- the server never
// silently recaptures and serves part N of a different screenshot.
const (
	FrameStoreMaxFrames = 4
	FrameStoreTTL       = 5 * time.Minute
	// FrameChunkRawBytes is the raw JPEG bytes per chunk part
	// (~5.5KB base64 on the wire, safely under tunnel truncation).
	FrameChunkRawBytes = 4096
	// FrameChunkJPEGBytes is the capture budget for a fresh
	// capture_screen_chunk frame (part=0 without frameId).
	FrameChunkJPEGBytes = 120_000
)

// captureCompact is the capture seam (tests substitute deterministic
// frames); production is the privacy-safe compact capture.
var captureCompact = system.CaptureSafeCompact

// frameMeta identifies one cached frame to the caller.
type frameMeta struct {
	ID         string
	SHA256     string // hex SHA-256 of the whole raw JPEG
	Parts      int
	TotalBytes int
}

// headerLines is the observe/capture_screen text header: enough for a
// truncated caller to fetch this exact frame via capture_screen_chunk.
func (m frameMeta) headerLines() string {
	return "frameId=" + m.ID +
		"\nframeSha256=" + m.SHA256 +
		"\nparts=" + strconv.Itoa(m.Parts) +
		"\ntotalBytes=" + strconv.Itoa(m.TotalBytes)
}

type cachedFrame struct {
	meta    frameMeta
	jpeg    []byte // immutable copy; never mutated after put
	created time.Time
}

func frameParts(totalBytes int) int {
	parts := (totalBytes + FrameChunkRawBytes - 1) / FrameChunkRawBytes
	if parts < 1 {
		parts = 1
	}
	return parts
}

// frameStore is the zero-value-ready multi-frame cache on Server.
type frameStore struct {
	mu     sync.Mutex
	frames map[string]*cachedFrame
	order  []string // frameIds oldest -> newest (eviction order)
	seq    uint64
	now    func() time.Time // test seam; nil = time.Now
}

func (fs *frameStore) clock() time.Time {
	if fs.now != nil {
		return fs.now()
	}
	return time.Now()
}

// pruneLocked drops expired frames. Caller holds mu.
func (fs *frameStore) pruneLocked(now time.Time) {
	kept := fs.order[:0]
	for _, id := range fs.order {
		if f, ok := fs.frames[id]; ok && now.Sub(f.created) <= FrameStoreTTL {
			kept = append(kept, id)
		} else {
			delete(fs.frames, id)
		}
	}
	// Zero the tail so evicted ids are not retained by the array.
	for i := len(kept); i < len(fs.order); i++ {
		fs.order[i] = ""
	}
	fs.order = kept
}

func (fs *frameStore) removeLocked(id string) {
	delete(fs.frames, id)
	for i, oid := range fs.order {
		if oid == id {
			fs.order = append(fs.order[:i], fs.order[i+1:]...)
			return
		}
	}
}

// put caches a copy of jpeg under a fresh frameId, evicting the
// oldest frames so at most FrameStoreMaxFrames remain.
func (fs *frameStore) put(jpeg []byte) frameMeta {
	sum := sha256.Sum256(jpeg)
	fs.mu.Lock()
	defer fs.mu.Unlock()
	now := fs.clock()
	if fs.frames == nil {
		fs.frames = make(map[string]*cachedFrame)
	}
	fs.pruneLocked(now)
	fs.seq++
	id := "frame-" + strconv.FormatUint(fs.seq, 10) +
		"-" + strconv.FormatInt(now.UnixNano(), 36)
	meta := frameMeta{
		ID:         id,
		SHA256:     hex.EncodeToString(sum[:]),
		Parts:      frameParts(len(jpeg)),
		TotalBytes: len(jpeg),
	}
	fs.frames[id] = &cachedFrame{
		meta:    meta,
		jpeg:    append([]byte(nil), jpeg...),
		created: now,
	}
	fs.order = append(fs.order, id)
	for len(fs.order) > FrameStoreMaxFrames {
		fs.removeLocked(fs.order[0])
	}
	return meta
}

// get returns the cached frame, or false if the id is unknown,
// expired, evicted, or already released by a complete ack.
func (fs *frameStore) get(id string) (*cachedFrame, bool) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.pruneLocked(fs.clock())
	f, ok := fs.frames[id]
	return f, ok
}

// ack reports the parts missing from have (duplicates and
// out-of-range entries are ignored). A complete ack releases the
// frame. found=false means the frameId is unknown/stale.
func (fs *frameStore) ack(id string, have []int) (meta frameMeta, missing []int, complete, found bool) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.pruneLocked(fs.clock())
	f, ok := fs.frames[id]
	if !ok {
		return frameMeta{}, nil, false, false
	}
	seen := make(map[int]bool, len(have))
	for _, p := range have {
		if p >= 0 && p < f.meta.Parts {
			seen[p] = true
		}
	}
	missing = []int{}
	for p := 0; p < f.meta.Parts; p++ {
		if !seen[p] {
			missing = append(missing, p)
		}
	}
	complete = len(missing) == 0
	if complete {
		fs.removeLocked(id) // complete ack releases the frame
	}
	return f.meta, missing, complete, true
}

func (fs *frameStore) clear() {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.frames = nil
	fs.order = nil
}

func (fs *frameStore) len() int {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.pruneLocked(fs.clock())
	return len(fs.frames)
}

// clearFrames drops every cached screenshot (Stop).
func (s *Server) clearFrames() { s.frames.clear() }

func clampCaptureWidth(mw int) int {
	if mw > 960 || mw < 320 {
		return 960
	}
	return mw
}

// captureAndCacheFrame captures one frame within budget and caches
// the exact bytes returned, so chunk fetches serve the same frame
// the caller was shown (no recapture mismatch).
func (s *Server) captureAndCacheFrame(maxWidth, budget int) (frameMeta, []byte, error) {
	frame, err := captureCompact(clampCaptureWidth(maxWidth), budget)
	if err != nil {
		return frameMeta{}, nil, err
	}
	if frame == nil || len(frame.JPEG) == 0 {
		return frameMeta{}, nil, fmt.Errorf("empty frame")
	}
	meta := s.frames.put(frame.JPEG)
	return meta, frame.JPEG, nil
}

func staleFrameText(frameID string) string {
	return "stale frameId: " + frameID + " is unknown, expired (5m TTL), evicted, or released; " +
		"restart capture_screen_chunk at part=0 without frameId for a new frame, " +
		"pass the returned frameId for every part, and never mix parts from different frameIds"
}

// formatFramePart renders one chunk response: JSON-ish header lines
// in protocol order, then data=<base64 of the raw part bytes>.
func formatFramePart(f *cachedFrame, part int) string {
	lo := part * FrameChunkRawBytes
	hi := lo + FrameChunkRawBytes
	if hi > len(f.jpeg) {
		hi = len(f.jpeg)
	}
	raw := f.jpeg[lo:hi]
	partSum := sha256.Sum256(raw)
	return "frameId=" + f.meta.ID +
		"\npart=" + strconv.Itoa(part) +
		"\nparts=" + strconv.Itoa(f.meta.Parts) +
		"\npartBytes=" + strconv.Itoa(len(raw)) +
		"\ntotalBytes=" + strconv.Itoa(f.meta.TotalBytes) +
		"\npartSha256=" + hex.EncodeToString(partSum[:]) +
		"\nframeSha256=" + f.meta.SHA256 +
		"\ndata=" + base64.StdEncoding.EncodeToString(raw)
}

// chunkText implements capture_screen_chunk v2:
//   - part=0 without frameId: capture a new frame (120KB budget),
//     cache it, return part 0.
//   - any part (including 0) with frameId: serve that cached frame;
//     idempotent and retryable in any order. This is how a caller
//     whose desktop_observe/capture_screen response was truncated
//     fetches the same frame instead of recapturing a different one.
//   - part>0 without frameId, or an unknown/expired/evicted/released
//     frameId: explicit stale error, never a silent recapture.
func (s *Server) chunkText(part int, frameID string, maxWidth int) string {
	if part < 0 {
		return "part out of range: part must be >= 0"
	}
	if frameID == "" {
		if part > 0 {
			return "stale frameId: frameId is required for part>0; " +
				"restart capture_screen_chunk at part=0 and pass the returned frameId for every part"
		}
		meta, _, err := s.captureAndCacheFrame(maxWidth, FrameChunkJPEGBytes)
		if err != nil {
			return "Capture failed: " + err.Error()
		}
		frameID = meta.ID
	}
	f, ok := s.frames.get(frameID)
	if !ok {
		return staleFrameText(frameID)
	}
	if part >= f.meta.Parts {
		return "part out of range: frameId=" + f.meta.ID +
			" part=" + strconv.Itoa(part) +
			" parts=" + strconv.Itoa(f.meta.Parts) +
			"; fetch part=0.." + strconv.Itoa(f.meta.Parts-1) + " with the same frameId"
	}
	return formatFramePart(f, part)
}

// ackText implements capture_frame_ack: report missing parts, and
// release the frame once the caller provably has all of them.
func (s *Server) ackText(frameID string, have []int) string {
	if frameID == "" {
		return "unknown frameId: capture_frame_ack needs the frameId from capture_screen_chunk/desktop_observe/capture_screen"
	}
	meta, missing, complete, found := s.frames.ack(frameID, have)
	if !found {
		return "unknown frameId: " + frameID + " is stale, expired (5m TTL), evicted, or already released; " +
			"restart capture_screen_chunk at part=0 without frameId for a new frame"
	}
	parts := make([]string, len(missing))
	for i, p := range missing {
		parts[i] = strconv.Itoa(p)
	}
	out := "frameId=" + meta.ID +
		"\nparts=" + strconv.Itoa(meta.Parts) +
		"\ntotalBytes=" + strconv.Itoa(meta.TotalBytes) +
		"\nframeSha256=" + meta.SHA256 +
		"\nmissing=[" + strings.Join(parts, ",") + "]" +
		"\ncomplete=" + strconv.FormatBool(complete)
	if complete {
		out += "\nreleased=true"
	} else {
		out += "\nfetch only the missing parts with capture_screen_chunk and the same frameId, verify each partSha256, then ack again"
	}
	return out
}
