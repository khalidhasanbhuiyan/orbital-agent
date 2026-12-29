package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"orbital-agent/internal/config"
)

// Paired + transport ready but no recent Muse call: voice must
// queue (so Muse's listener reconnects), not refuse with
// "not connected". Bangla text must survive queue + history as
// UTF-8, never ?????.
func TestPairedWaitingVoiceQueuesBangla(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ORBITAL_CHAT_HISTORY_FILE", filepath.Join(dir, "chat-history.json"))
	a := &app{
		store:         config.NewStoreAt(filepath.Join(dir, "cfg")),
		museQueuePath: filepath.Join(dir, "muse-queue.json"),
	}
	_, _ = a.store.Update(func(c *config.Config) { c.MusePaired = true })
	a.bridgeEndpointFn = func() (string, string, bool) {
		return "https://orbital-relay.example.workers.dev/mcp?room=x", "relay", true
	}
	if state, connected := a.museBridgeState(); state != "waiting" || connected {
		t.Fatalf("state=%q connected=%v, want waiting/false", state, connected)
	}
	text := "আমার ডাউনলোড ফোল্ডার খোলো"
	resp := a.museBrainReply(text, "bn", true)
	if resp.PendingMuseID == "" {
		t.Fatalf("paired waiting voice must queue, got %+v", resp)
	}
	if strings.Contains(resp.Reply, "সংযুক্ত নয়") || !strings.Contains(resp.Reply, "অপেক্ষা") {
		t.Fatalf("reply must say waiting, got %q", resp.Reply)
	}
	if resp.SpeakText == "" || strings.Contains(resp.SpeakText, "?") {
		t.Fatalf("speak text broken: %q", resp.SpeakText)
	}
	raw, err := os.ReadFile(a.museQueuePath)
	if err != nil || !strings.Contains(string(raw), text) || strings.Contains(string(raw), "????") {
		t.Fatalf("queue file lost Bangla: %v %s", err, raw)
	}
	cmd := a.nextMuseCommand()
	if !strings.HasPrefix(cmd, text) {
		t.Fatalf("next command lost Bangla: %q", cmd)
	}
	// Reply to a voice command speaks, and history keeps Bangla.
	a.pushMuseReply("খুলে দিয়েছি।", false, resp.PendingMuseID)
	out := a.drainMuseReplies()
	if len(out) != 1 || !out[0].Speak || out[0].Text != "খুলে দিয়েছি।" {
		t.Fatalf("voice reply must speak Bangla: %+v", out)
	}
	hist := loadChatHistory()
	found := false
	for _, m := range hist {
		if strings.Contains(m.Text, "????") {
			t.Fatalf("history has ?????: %+v", m)
		}
		if m.Text == "খুলে দিয়েছি।" {
			found = true
		}
	}
	if !found {
		t.Fatalf("history missing Bangla reply: %+v", hist)
	}
}

// Unpaired still refuses directly and queues nothing.
func TestUnpairedVoiceRefuses(t *testing.T) {
	dir := t.TempDir()
	a := &app{
		store:         config.NewStoreAt(filepath.Join(dir, "cfg")),
		museQueuePath: filepath.Join(dir, "muse-queue.json"),
	}
	a.bridgeEndpointFn = func() (string, string, bool) {
		return "https://orbital-relay.example.workers.dev/mcp?room=x", "relay", true
	}
	resp := a.museBrainReply("hello", "en", true)
	if resp.PendingMuseID != "" || a.museQueueLen() != 0 ||
		!strings.Contains(resp.Reply, "not connected") {
		t.Fatalf("unpaired must refuse without queue: %+v", resp)
	}
}

// Long-poll wait returns the instant a command queues.
func TestWaitCommandWakesInstantly(t *testing.T) {
	dir := t.TempDir()
	a := &app{museQueuePath: filepath.Join(dir, "muse-queue.json")}
	done := make(chan string, 1)
	go func() { done <- a.nextMuseCommandWait(10) }()
	// Give the waiter a moment to block, then queue.
	deadline := time.Now().Add(2 * time.Second)
	for {
		a.museMu.Lock()
		ready := a.museQueueNotify != nil
		a.museMu.Unlock()
		if ready || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	start := time.Now()
	if _, _, ok := a.queueMuseCommand("এখনই উত্তর দাও", true); !ok {
		t.Fatal("queue failed")
	}
	select {
	case cmd := <-done:
		if !strings.HasPrefix(cmd, "এখনই উত্তর দাও") {
			t.Fatalf("wait returned %q", cmd)
		}
		if time.Since(start) > 2*time.Second {
			t.Fatalf("wait took %v, want instant", time.Since(start))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("wait never woke")
	}
	if got := a.nextMuseCommandWait(1); got != "" {
		t.Fatalf("empty wait returned %q", got)
	}
}

func TestPairedConnectingVoiceQueues(t *testing.T) {
	dir := t.TempDir()
	a := &app{store: config.NewStoreAt(filepath.Join(dir, "cfg")), museQueuePath: filepath.Join(dir, "q.json")}
	_, _ = a.store.Update(func(c *config.Config) { c.MusePaired = true })
	resp := a.museBrainReply("hello", "en", true)
	if resp.PendingMuseID == "" {
		t.Fatalf("paired connecting must queue: %+v", resp)
	}
}
