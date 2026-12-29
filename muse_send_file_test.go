package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"orbital-agent/internal/config"
	"orbital-agent/internal/muse"
)

func TestReceiveReplyFileChunkSong(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ORBITAL_CHAT_HISTORY_FILE", filepath.Join(dir, "history.json"))
	a := &app{store: config.NewStoreAt(filepath.Join(dir, "cfg"))}
	data := bytes.Repeat([]byte("song-bytes-"), 40000) // >256KB, 2 chunks
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	parts := (len(data) + replyChunkBytes - 1) / replyChunkBytes
	mk := func(part int) muse.FileChunk {
		lo := part * replyChunkBytes
		hi := lo + replyChunkBytes
		if hi > len(data) {
			hi = len(data)
		}
		return muse.FileChunk{Name: "amar-gaan.mp3", Size: int64(len(data)), SHA256: sha,
			Part: part, Parts: parts, Data: data[lo:hi], Caption: "Tomar gaan", CommandID: "c1"}
	}
	msg, err := a.receiveReplyFileChunk(mk(1)) // out of order ok
	if err != nil || !strings.Contains(msg, "received") {
		t.Fatalf("chunk1: %q %v", msg, err)
	}
	if got := a.drainMuseReplies(); len(got) != 0 {
		t.Fatal("half file must not show")
	}
	msg, err = a.receiveReplyFileChunk(mk(0))
	if err != nil || !strings.Contains(msg, "shown in Orbital") {
		t.Fatalf("chunk0: %q %v", msg, err)
	}
	replies := a.drainMuseReplies()
	if len(replies) != 1 || len(replies[0].Files) != 1 {
		t.Fatalf("replies %+v", replies)
	}
	f := replies[0].Files[0]
	if f.Name != "amar-gaan.mp3" || f.Size != int64(len(data)) || f.SHA256 != sha {
		t.Fatalf("meta %+v", f)
	}
	// duplicate final chunk: no second showing
	msg, err = a.receiveReplyFileChunk(mk(0))
	if err != nil || !strings.Contains(msg, "already") {
		t.Fatalf("dup: %q %v", msg, err)
	}
	if got := a.drainMuseReplies(); len(got) != 0 {
		t.Fatal("duplicate must not show twice")
	}
}

func TestReceiveReplyFileChunkRejectsBadHash(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ORBITAL_CHAT_HISTORY_FILE", filepath.Join(dir, "history.json"))
	a := &app{store: config.NewStoreAt(filepath.Join(dir, "cfg"))}
	data := []byte("hello")
	bad := strings.Repeat("0", 64)
	_, err := a.receiveReplyFileChunk(muse.FileChunk{
		Name: "x.txt", Size: int64(len(data)), SHA256: bad, Part: 0, Parts: 1, Data: data})
	if err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("want mismatch, got %v", err)
	}
	if got := a.drainMuseReplies(); len(got) != 0 {
		t.Fatal("bad file must not show")
	}
	if _, err := os.Stat(filepath.Join(dir, "cfg", "incoming", bad)); !os.IsNotExist(err) {
		t.Fatal("scratch must be cleaned on mismatch")
	}
}
