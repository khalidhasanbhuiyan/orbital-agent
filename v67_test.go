package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"orbital-agent/internal/security"
)

// v6.7 live bug: Muse Ready, "what can you do Muse?" showed a
// final-looking placeholder but pendingUserCommands=0 and
// orbital_next_command empty 3x. Queue must persist across restart,
// survive polling until orbital_reply, and pending must reflect it.
func TestV67MuseQueuePersistsUntilReply(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "muse-queue.json")
	a := &app{museQueuePath: path}
	id, pending, ok := a.queueMuseCommand("what can you do Muse?", false)
	if !ok || id == "" || pending != 1 || a.museQueueLen() != 1 {
		t.Fatalf("queue id=%q pending=%d ok=%v", id, pending, ok)
	}
	// Simulated restart/update: brand-new app, same file.
	b := &app{museQueuePath: path}
	if b.museQueueLen() != 1 {
		t.Fatalf("after restart pending=%d want 1", b.museQueueLen())
	}
	cmd := b.nextMuseCommand()
	if !strings.HasPrefix(cmd, "what can you do Muse?") || !strings.Contains(cmd, id) {
		t.Fatalf("next %q", cmd)
	}
	// Picked is not answered: still pending, no instant re-delivery.
	if b.museQueueLen() != 1 {
		t.Fatalf("picked pending=%d want 1", b.museQueueLen())
	}
	if again := b.nextMuseCommand(); again != "" {
		t.Fatalf("fresh pick re-delivered: %q", again)
	}
	// Lost poll response: stale pick re-delivers (at-least-once).
	b.museMu.Lock()
	b.museQueue[0].PickedAt = time.Now().Add(-2 * museRedeliverAfter).UnixNano()
	b.saveMuseQueueLocked()
	b.museMu.Unlock()
	if cmd2 := b.nextMuseCommand(); !strings.Contains(cmd2, id) {
		t.Fatalf("redelivery %q", cmd2)
	}
	// Reply with id clears exactly it, persists, carries commandId.
	b.pushMuseReply("Ami Orbital, laptop-e kaj korte pari.", false, id)
	if b.museQueueLen() != 0 {
		t.Fatalf("after reply pending=%d", b.museQueueLen())
	}
	c := &app{museQueuePath: path}
	if c.museQueueLen() != 0 || c.nextMuseCommand() != "" {
		t.Fatal("answered command must stay gone after restart")
	}
	out := b.drainMuseReplies()
	if len(out) != 1 || out[0].CommandID != id {
		t.Fatalf("replies %+v", out)
	}
}

// Muse selected: ALL chat (question too) queues with a waiting
// placeholder id, no provider signature, voice flag carried.
func TestV67MuseChatPlaceholder(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a, h := testApp(t)
	cookie, csrf := login(t, a, h)
	post := func(path, body string) map[string]any {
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
	post("/api/brain/select", `{"brain":"muse"}`)
	out := post("/api/chat", `{"text":"what can you do Muse?","voice":true}`)
	if out["engine"] != "muse-bridge" || out["pendingMuseId"] == "" || out["pendingMuseId"] == nil {
		t.Fatalf("placeholder: %v", out)
	}
	if out["provider"] != nil && out["provider"] != "" {
		t.Fatalf("placeholder must not be signed final: %v", out)
	}
	if a.museQueueLen() != 1 {
		t.Fatalf("pending=%d want 1", a.museQueueLen())
	}
	info := a.musePendingInfo()
	if len(info) != 1 || info[0]["state"] != "waiting" {
		t.Fatalf("pending info %v", info)
	}
	// Voice entry: reply speaks even if Muse forgets speak=true.
	_ = a.nextMuseCommand()
	a.pushMuseReply("answer", false, "")
	replies := a.drainMuseReplies()
	if len(replies) != 1 || !replies[0].Speak {
		t.Fatalf("voice reply must speak: %+v", replies)
	}
}
