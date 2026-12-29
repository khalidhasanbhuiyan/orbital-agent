package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"orbital-agent/internal/muse"
	"orbital-agent/internal/uploads"
)

// Files Muse sends back into Orbital chat (generated song, image,
// video, document). Chunks land in a scratch dir keyed by the
// file's sha256; only a complete, hash-verified file is saved to
// the upload store and shown. A half-sent file never appears.

const maxReplyFileBytes = 100 << 20 // 100 MB: songs/clips/docs, not ISOs
const replyChunkBytes = 256 << 10

var replyFileMu sync.Mutex

func (a *app) receiveReplyFileChunk(c muse.FileChunk) (string, error) {
	name := strings.TrimSpace(c.Name)
	if name == "" {
		return "", fmt.Errorf("name required")
	}
	if c.Size <= 0 || c.Size > maxReplyFileBytes {
		return "", fmt.Errorf("size must be 1..%d bytes", maxReplyFileBytes)
	}
	sha := strings.ToLower(strings.TrimSpace(c.SHA256))
	if len(sha) != 64 {
		return "", fmt.Errorf("sha256 required (64 hex)")
	}
	if _, err := hex.DecodeString(sha); err != nil {
		return "", fmt.Errorf("sha256 must be hex")
	}
	parts := int((c.Size + replyChunkBytes - 1) / replyChunkBytes)
	if c.Parts != parts {
		return "", fmt.Errorf("parts must be %d for %d bytes at %d/chunk", parts, c.Size, replyChunkBytes)
	}
	if c.Part < 0 || c.Part >= parts {
		return "", fmt.Errorf("part out of range 0..%d", parts-1)
	}
	want := int64(replyChunkBytes)
	if c.Part == parts-1 {
		want = c.Size - int64(parts-1)*replyChunkBytes
	}
	if int64(len(c.Data)) != want {
		return "", fmt.Errorf("part %d must be %d raw bytes, got %d", c.Part, want, len(c.Data))
	}

	replyFileMu.Lock()
	defer replyFileMu.Unlock()
	scratch := filepath.Join(a.store.Dir(), "incoming", sha)
	// Already delivered (retry of the final chunk): say so, do not
	// show the file twice.
	if idRaw, err := os.ReadFile(filepath.Join(scratch, "done")); err == nil {
		if _, ok := a.uploadStore().Get(strings.TrimSpace(string(idRaw))); ok {
			return "File already in Orbital chat: " + name, nil
		}
		os.RemoveAll(scratch) // stored copy gone: allow a fresh send
	}
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		return "", err
	}
	if cap := strings.TrimSpace(c.Caption); cap != "" {
		_ = os.WriteFile(filepath.Join(scratch, "caption"), []byte(cap), 0o600)
	}
	partPath := filepath.Join(scratch, fmt.Sprintf("part-%06d", c.Part))
	if err := os.WriteFile(partPath, c.Data, 0o600); err != nil {
		return "", err
	}
	var missing []string
	for i := 0; i < parts; i++ {
		if _, err := os.Stat(filepath.Join(scratch, fmt.Sprintf("part-%06d", i))); err != nil {
			missing = append(missing, fmt.Sprint(i))
		}
	}
	if len(missing) > 0 {
		return fmt.Sprintf("Chunk %d/%d received. Missing parts: %s.", c.Part+1, parts, strings.Join(missing, ",")), nil
	}
	// Complete: assemble + verify before anything is shown.
	tmp, err := os.CreateTemp(scratch, "assembled-*")
	if err != nil {
		return "", err
	}
	h := sha256.New()
	w := io.MultiWriter(tmp, h)
	for i := 0; i < parts; i++ {
		b, err := os.ReadFile(filepath.Join(scratch, fmt.Sprintf("part-%06d", i)))
		if err != nil {
			tmp.Close()
			return "", err
		}
		if _, err := w.Write(b); err != nil {
			tmp.Close()
			return "", err
		}
	}
	tmp.Close()
	if got := hex.EncodeToString(h.Sum(nil)); got != sha {
		os.RemoveAll(scratch)
		return "", fmt.Errorf("sha256 mismatch: assembled %s, expected %s. Send the file again.", got, sha)
	}
	f, err := os.Open(tmp.Name())
	if err != nil {
		return "", err
	}
	meta, err := a.uploadStore().Save(name, f)
	f.Close()
	if err != nil {
		return "", err
	}
	_ = os.WriteFile(filepath.Join(scratch, "done"), []byte(meta.ID), 0o600)
	for i := 0; i < parts; i++ {
		_ = os.Remove(filepath.Join(scratch, fmt.Sprintf("part-%06d", i)))
	}
	_ = os.Remove(tmp.Name())
	caption := strings.TrimSpace(c.Caption)
	if caption == "" {
		if b, err := os.ReadFile(filepath.Join(scratch, "caption")); err == nil {
			caption = strings.TrimSpace(string(b))
		}
	}
	if caption == "" {
		caption = meta.Name
	}
	a.pushMuseFileReply(caption, c.CommandID, []uploads.Meta{meta})
	return "File shown in Orbital chat: " + meta.Name + " (" + fmt.Sprint(meta.Size) + " bytes, " + meta.Kind + "). Now orbital_reply with your text.", nil
}
