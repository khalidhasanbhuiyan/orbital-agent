package relay

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Envelope v2 (v7.7 relay data plane). All v2 fields are optional on
// the wire, so a v1 peer (kind/part/parts/sha256/frameId absent)
// still interoperates for small bodies:
//
//	kind      "" | "response" (single) | "part" | "ack"
//	part      1-based slice index (1..parts); 1-based so part 1 is
//	          distinguishable from an absent field under omitempty
//	parts     total slices in this response
//	sha256    hex SHA-256 of the WHOLE response body
//	partSha256 hex SHA-256 of this slice's body (kind="part" only)
//	frameId   groups the parts of one response attempt; a part whose
//	          frameId/parts/sha256/status disagrees with earlier
//	          parts of the same pending id is corruption
//
// A response body over partThresholdBytes is sent as sequenced part
// envelopes of at most partSliceBytes each, in order, and the sender
// waits for the relay's final ack (kind="ack", status 200) before
// treating the response as delivered. The relay reassembles per
// pending id, verifies every slice hash and the whole-body hash,
// and only then answers the waiting HTTP request. A corrupt,
// mismatched, or missing part (final part arrived with earlier ones
// absent, assembly timeout, or WS drop mid-assembly) answers that
// HTTP request 502 with an explicit error — never a partial body.
// relay-worker/worker.js mirrors this logic exactly.
const (
	envelopeKindResponse = "response"
	envelopeKindPart     = "part"
	envelopeKindAck      = "ack"

	partThresholdBytes = 24 << 10 // split only above 24 KiB
	partSliceBytes     = 16 << 10 // 16 KiB body slices
	maxEnvelopeParts   = 512      // 512*16 KiB = 8 MiB, the WS cap
	maxEnvelopeBody    = maxEnvelopeParts * partSliceBytes

	// verifyObservePadBytes is the observe-size verify payload.
	verifyObservePadBytes = 32768
)

// partAssemblyTimeout bounds how long the relay waits for the rest
// of a parted response before answering 502 (missing part). A var
// so tests can shrink it.
var partAssemblyTimeout = 30 * time.Second

// ackTimeout bounds the client's wait for the relay's final ack.
var ackTimeout = 15 * time.Second

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func isSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

func newFrameID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// sliceBody cuts body into <=partSliceBytes slices on UTF-8 rune
// boundaries, so every slice is valid UTF-8 and survives JSON
// encoding byte-for-byte (a mid-rune cut would be mangled to
// U+FFFD by encoding/json and fail its own slice hash).
func sliceBody(body string) []string {
	var out []string
	for len(body) > partSliceBytes {
		cut := partSliceBytes
		for cut > 0 && !utf8.RuneStart(body[cut]) {
			cut--
		}
		if cut == 0 { // cannot happen for valid UTF-8; stay safe
			cut = partSliceBytes
		}
		out = append(out, body[:cut])
		body = body[cut:]
	}
	return append(out, body)
}

// splitResponse turns one executed MCP response into the envelope(s)
// to send: a single kind="response" envelope at or under the
// threshold, otherwise sequenced kind="part" envelopes. A body over
// the hard cap becomes an explicit 502 response, never a truncation.
func splitResponse(resp Envelope) []Envelope {
	frameID := newFrameID()
	if len(resp.Body) > maxEnvelopeBody {
		body := fmt.Sprintf("relay: response body %d bytes exceeds %d byte relay cap", len(resp.Body), maxEnvelopeBody)
		return []Envelope{{
			ID: resp.ID, Kind: envelopeKindResponse, FrameID: frameID,
			Status: 502, Body: body, SHA256: sha256Hex([]byte(body)),
		}}
	}
	whole := sha256Hex([]byte(resp.Body))
	if len(resp.Body) <= partThresholdBytes {
		return []Envelope{{
			ID: resp.ID, Kind: envelopeKindResponse, FrameID: frameID,
			Status: resp.Status, Body: resp.Body, SHA256: whole,
		}}
	}
	slices := sliceBody(resp.Body)
	if len(slices) > maxEnvelopeParts {
		// Rune-boundary cuts can push a near-cap multibyte body
		// over the part count; explicit 502, never truncation.
		body := fmt.Sprintf("relay: response body %d bytes exceeds %d part relay cap", len(resp.Body), maxEnvelopeParts)
		return []Envelope{{
			ID: resp.ID, Kind: envelopeKindResponse, FrameID: frameID,
			Status: 502, Body: body, SHA256: sha256Hex([]byte(body)),
		}}
	}
	out := make([]Envelope, len(slices))
	for i, slice := range slices {
		out[i] = Envelope{
			ID: resp.ID, Kind: envelopeKindPart, FrameID: frameID,
			Part: i + 1, Parts: len(slices),
			Status: resp.Status, Body: slice,
			SHA256: whole, PartSHA256: sha256Hex([]byte(slice)),
		}
	}
	return out
}

// ackEnvelope is the relay's acknowledgement for a parted response:
// status 202 = part accepted, more expected; 200 = complete and
// hash-verified; 502 = reassembly failed (see Body).
func ackEnvelope(env Envelope, status int, body string) Envelope {
	return Envelope{
		ID: env.ID, Kind: envelopeKindAck, FrameID: env.FrameID,
		Part: env.Part, Parts: env.Parts, SHA256: env.SHA256,
		Status: status, Body: body,
	}
}

// partAssembly is the relay-side reassembly state for one pending id.
type partAssembly struct {
	room     string
	frameID  string
	wholeSHA string
	parts    int
	status   int
	slices   map[int]string
	timer    *time.Timer
	owner    *wsConn // WS that sent the parts; nil for long-poll
}

// validatePart checks one part envelope in isolation (not against
// earlier parts). Returns a human-readable corruption reason or "".
func validatePart(env Envelope) string {
	switch {
	case env.FrameID == "":
		return "missing frameId"
	case env.Parts < 2 || env.Parts > maxEnvelopeParts:
		return fmt.Sprintf("parts %d out of range", env.Parts)
	case env.Part < 1 || env.Part > env.Parts:
		return fmt.Sprintf("part %d out of range 1..%d", env.Part, env.Parts)
	case len(env.Body) == 0 || len(env.Body) > partSliceBytes:
		return fmt.Sprintf("part body %d bytes out of range", len(env.Body))
	case !isSHA256Hex(env.SHA256):
		return "missing/invalid whole-body sha256"
	case !isSHA256Hex(env.PartSHA256):
		return "missing/invalid part sha256"
	case !strings.EqualFold(sha256Hex([]byte(env.Body)), env.PartSHA256):
		return fmt.Sprintf("part %d sha256 mismatch", env.Part)
	}
	return ""
}
