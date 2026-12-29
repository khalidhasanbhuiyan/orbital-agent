package muse

// v7.28.6 any-type upload to Muse: files the user attaches in
// Orbital (photo/video/docs/anything, up to 2 GB) are fetchable by
// the connected Muse brain in verified chunks — same protocol
// family as capture_screen_chunk. list_uploads shows metadata;
// fetch_upload_chunk returns 48 KB raw parts as base64 with
// part/total/sha256 headers so large files reassemble exactly.

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"orbital-agent/internal/uploads"
)

const UploadChunkRawBytes = 48 << 10

func (s *Server) uploadStore() *uploads.Store {
	if s.Store == nil {
		return nil
	}
	return uploads.New(filepath.Join(s.Store.Dir(), "uploads"))
}

func (s *Server) listUploadsText() string {
	st := s.uploadStore()
	if st == nil {
		return "Uploads unavailable."
	}
	ms := st.List()
	if len(ms) == 0 {
		return "No attached files."
	}
	var b strings.Builder
	for _, m := range ms {
		fmt.Fprintf(&b, "id=%s name=%s size=%d type=%s kind=%s sha256=%s parts=%d\n",
			m.ID, m.Name, m.Size, m.Type, m.Kind, m.SHA256,
			(m.Size+UploadChunkRawBytes-1)/UploadChunkRawBytes)
	}
	b.WriteString("Fetch bytes with fetch_upload_chunk {id, part} for part=0..parts-1; verify each partSha256, concatenate raw bytes in order, verify sha256.")
	return b.String()
}

func (s *Server) fetchUploadChunkText(id string, part int) string {
	st := s.uploadStore()
	if st == nil {
		return "Uploads unavailable."
	}
	m, ok := st.Get(strings.TrimSpace(id))
	if !ok {
		return "Unknown upload id. Call list_uploads for current ids."
	}
	parts := int((m.Size + UploadChunkRawBytes - 1) / UploadChunkRawBytes)
	if parts == 0 {
		parts = 1
	}
	if part < 0 || part >= parts {
		return fmt.Sprintf("Part out of range: parts=%d, ask part 0..%d.", parts, parts-1)
	}
	f, err := os.Open(m.Path)
	if err != nil {
		return "Attached file could not be read: " + err.Error()
	}
	defer f.Close()
	buf := make([]byte, UploadChunkRawBytes)
	n, err := f.ReadAt(buf, int64(part)*UploadChunkRawBytes)
	if err != nil && n == 0 {
		return "Attached file chunk read failed: " + err.Error()
	}
	buf = buf[:n]
	sum := sha256.Sum256(buf)
	return fmt.Sprintf("id=%s\nname=%s\npart=%d\nparts=%d\npartBytes=%d\ntotalBytes=%d\npartSha256=%s\nsha256=%s\ndata=%s",
		m.ID, m.Name, part, parts, n, m.Size,
		hex.EncodeToString(sum[:]), m.SHA256,
		base64.StdEncoding.EncodeToString(buf))
}
