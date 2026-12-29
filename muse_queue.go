package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"orbital-agent/internal/config"
	"orbital-agent/internal/system"
	"orbital-agent/internal/uploads"
)

// persistent Muse command queue.
//
// Live v6.4 bug: user asked "what can you do Muse?" with Muse
// Ready, UI showed a final-looking "Sent to Muse brain..." but
// pendingUserCommands was 0 and orbital_next_command was empty 3x.
// The queue was memory-only []string and nextMuseCommand deleted on
// pop: an app restart/update between ask and poll, or a poll whose
// response was lost in the tunnel, silently dropped the command.
//
// Now: entries persist to muse-queue.json in the config dir (0600,
// atomic rename) until orbital_reply answers them. Polling marks an
// entry picked but does NOT delete it; a picked-but-unanswered entry
// is re-delivered after museRedeliverAfter (at-least-once), and
// pendingUserCommands counts every unanswered entry. No expiry and
// no silent trim: the only removal is a reply (or the user clearing
// the file). Cap is generous and refusal is honest, never a drop.

const museQueueCap = 1000
const museRedeliverAfter = 90 * time.Second
const museQueueMaxAge = 24 * time.Hour // stale queue expiry

type museQueuedCommand struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	Voice    bool   `json:"voice,omitempty"`
	Brain    string `json:"brain,omitempty"` // selection when queued (exclusivity pin)
	QueuedAt int64  `json:"queuedAt"`        // unix nano
	PickedAt int64  `json:"pickedAt,omitempty"`
}

func (a *app) museQueueFile() string {
	if a.museQueuePath != "" {
		return a.museQueuePath
	}
	if p := os.Getenv("ORBITAL_MUSE_QUEUE_FILE"); p != "" {
		return p
	}
	return filepath.Join(config.ConfigDir(), "muse-queue.json")
}

// loadMuseQueueLocked: caller holds museMu. A corrupt queue file is
// NEVER silently dropped: the original bytes are preserved as a
// .corrupt-<timestamp> backup (0600) before starting empty, so
// queued commands remain recoverable by hand.
func (a *app) loadMuseQueueLocked() {
	if a.museQueueLoaded {
		return
	}
	a.museQueueLoaded = true
	path := a.museQueueFile()
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return
	}
	var entries []museQueuedCommand
	if json.Unmarshal(data, &entries) != nil {
		a.backupCorruptQueueLocked(path, data)
		return
	}
	valid := entries[:0]
	dropped := false
	for _, e := range entries {
		if e.ID == "" || strings.TrimSpace(e.Text) == "" || e.QueuedAt <= 0 {
			dropped = true
			continue
		}
		valid = append(valid, e)
	}
	if dropped {
		a.backupCorruptQueueLocked(path, data)
	}
	a.museQueue = valid
	a.pruneStaleMuseQueueLocked()
}

func (a *app) backupCorruptQueueLocked(path string, data []byte) {
	backup := fmt.Sprintf("%s.corrupt-%s", path, time.Now().Format("20060102-150405"))
	// Rename preserves the exact original; fall back to a copy.
	if err := os.Rename(path, backup); err != nil {
		_ = os.WriteFile(backup, data, 0o600)
	}
}

// pruneStaleMuseQueueLocked drops entries older than a day so a
// stale "6 waiting · oldest 28h" status can never persist.
func (a *app) pruneStaleMuseQueueLocked() {
	cutoff := time.Now().Add(-museQueueMaxAge).UnixNano()
	kept := a.museQueue[:0]
	for _, e := range a.museQueue {
		if e.QueuedAt >= cutoff {
			kept = append(kept, e)
		}
	}
	if len(kept) != len(a.museQueue) {
		a.museQueue = kept
		a.saveMuseQueueLocked()
	}
}

// saveMuseQueueLocked: caller holds museMu. Best-effort atomic write;
// in-memory state stays authoritative for this run if disk fails.
func (a *app) saveMuseQueueLocked() {
	path := a.museQueueFile()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	data, err := json.Marshal(a.museQueue)
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		_ = os.Rename(tmp, path)
	}
}

func newMuseCommandID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return hex.EncodeToString([]byte(time.Now().Format("150405.000000")))
	}
	return hex.EncodeToString(b)
}

// queueMuseCommand appends and persists. ok=false only at the cap —
// the caller must say so honestly instead of pretending it queued.
func (a *app) queueMuseCommand(text string, voice bool) (id string, pending int, ok bool) {
	a.museMu.Lock()
	defer a.museMu.Unlock()
	a.loadMuseQueueLocked()
	a.pruneStaleMuseQueueLocked() // prune per accessor, not only load
	if len(a.museQueue) >= museQueueCap {
		return "", len(a.museQueue), false
	}
	id = newMuseCommandID()
	brain := ""
	if a.ai != nil {
		brain = a.ai.Selection()
	}
	a.museQueue = append(a.museQueue, museQueuedCommand{
		ID: id, Text: text, Voice: voice, Brain: brain, QueuedAt: time.Now().UnixNano(),
	})
	a.saveMuseQueueLocked()
	if a.museQueueNotify != nil {
		close(a.museQueueNotify) // wake orbital_wait_command instantly
		a.museQueueNotify = nil
	}
	return id, len(a.museQueue), true
}

// nextMuseCommand delivers STRICTLY in order with a lease: only
// the head command is ever delivered. While its lease
// (museRedeliverAfter) is fresh, later commands are NOT delivered
// out of order and the head is not double-delivered; after the
// lease expires unanswered, the head is redelivered (at-least-once,
// same command id so a late reply still matches exactly it).
// Delivery is held while paused/stopped, and while another brain is
// selected (brain exclusivity: queued Muse work must not execute
// under a different selection; it resumes when Muse is reselected).
func (a *app) nextMuseCommand() string {
	a.museMu.Lock()
	defer a.museMu.Unlock()
	a.loadMuseQueueLocked()
	a.pruneStaleMuseQueueLocked()
	if len(a.museQueue) == 0 || a.isPaused() || system.IsStopped() {
		return ""
	}
	if a.ai != nil && len(a.museQueue) > 0 && a.museQueue[0].Brain == "muse" &&
		a.ai.Selection() != "muse" {
		return "" // queued under Muse, another brain now selected
	}
	now := time.Now()
	e := &a.museQueue[0]
	if e.PickedAt != 0 && now.Sub(time.Unix(0, e.PickedAt)) < museRedeliverAfter {
		return "" // head leased to Muse; order guard holds the rest
	}
	e.PickedAt = now.UnixNano()
	a.saveMuseQueueLocked()
	return e.Text + "\n[Orbital action instruction: if this is an instruction, actually execute it with desktop tools (open/type/click/hotkey/observe) and verify the result — do not only say you will do it. Any calculation: compute it exactly. If the user asks you to make/generate a song, image, video or document, send the actual file back with orbital_send_file (256 KB base64 chunks) before replying; text/lyrics alone do not count. Then orbital_reply with the result.]\n[orbital-command-id: " + e.ID + "]"
}

// museQueueLen counts unanswered commands (waiting + picked).
func (a *app) museQueueLen() int {
	a.museMu.Lock()
	defer a.museMu.Unlock()
	a.loadMuseQueueLocked()
	a.pruneStaleMuseQueueLocked()
	return len(a.museQueue)
}

// musePendingInfo feeds the UI waiting bubbles + honest timeout.
func (a *app) musePendingInfo() []map[string]any {
	a.museMu.Lock()
	defer a.museMu.Unlock()
	a.loadMuseQueueLocked()
	a.pruneStaleMuseQueueLocked()
	out := make([]map[string]any, 0, len(a.museQueue))
	now := time.Now()
	for _, e := range a.museQueue {
		state := "waiting"
		if e.PickedAt != 0 {
			state = "picked"
		}
		out = append(out, map[string]any{
			"id": e.ID, "state": state,
			"ageSec": int(now.Sub(time.Unix(0, e.QueuedAt)).Seconds()),
		})
	}
	return out
}

type museReply struct {
	Text      string         `json:"text"`
	Speak     bool           `json:"speak"`
	CommandID string         `json:"commandId,omitempty"`
	Files     []uploads.Meta `json:"files,omitempty"`
}

// pushMuseReply (v6.1, v6.7 id-matched): Muse answers a queued
// question as Orbital; the answered entry finally leaves the queue.
// Without an id, the oldest picked (else oldest) entry is cleared.
func (a *app) pushMuseReply(text string, speak bool, commandID string) {
	a.pushMuseReplyFiles(text, speak, commandID, nil)
}

// pushMuseFileReply shows a file Muse sent back. It does not clear
// the queued command: the text orbital_reply that follows does.
func (a *app) pushMuseFileReply(caption, commandID string, files []uploads.Meta) {
	a.museMu.Lock()
	a.museReplies = append(a.museReplies, museReply{Text: caption, CommandID: commandID, Files: files})
	if len(a.museReplies) > 20 {
		a.museReplies = a.museReplies[len(a.museReplies)-20:]
	}
	a.museMu.Unlock()
	appendChatHistoryFiles("orbital", caption, files)
}

func (a *app) pushMuseReplyFiles(text string, speak bool, commandID string, files []uploads.Meta) {
	a.museMu.Lock()
	defer a.museMu.Unlock()
	a.loadMuseQueueLocked()
	a.pruneStaleMuseQueueLocked()
	idx := -1
	for i, e := range a.museQueue {
		if commandID != "" && e.ID == commandID {
			idx = i
			break
		}
		if commandID == "" && e.PickedAt != 0 && idx == -1 {
			idx = i
		}
	}
	if idx == -1 && commandID == "" && len(a.museQueue) > 0 {
		idx = 0 // unknown non-empty id clears nothing
	}
	if idx == -1 && system.IsStopped() {
		return // late reply for a paused/stopped instruction: drop it
	}
	if idx >= 0 {
		if a.museQueue[idx].Voice {
			speak = true
		}
		if commandID == "" {
			commandID = a.museQueue[idx].ID
		}
		a.museQueue = append(a.museQueue[:idx], a.museQueue[idx+1:]...)
		a.saveMuseQueueLocked()
	}
	a.museReplies = append(a.museReplies, museReply{Text: text, Speak: speak, CommandID: commandID, Files: files})
	appendChatHistory("orbital", text)
	if len(a.museReplies) > 20 {
		a.museReplies = a.museReplies[len(a.museReplies)-20:]
	}
}

func (a *app) drainMuseReplies() []museReply {
	a.museMu.Lock()
	defer a.museMu.Unlock()
	out := a.museReplies
	a.museReplies = nil
	if out == nil {
		out = []museReply{}
	}
	return out
}

// clearMuseQueue drops every queued Muse command (Stop latch):
// commands queued before Stop must never execute after Resume.
func (a *app) clearMuseQueue() {
	a.museMu.Lock()
	defer a.museMu.Unlock()
	a.loadMuseQueueLocked()
	a.museQueue = nil
	a.saveMuseQueueLocked()
}

// nextMuseCommandWait long-polls for the head command: returns the
// instant one is queued instead of making Muse poll on a timer,
// so voice/chat replies start with near-zero added latency. The
// 250ms tick rechecks pause/lease/brain-selection changes.
func (a *app) nextMuseCommandWait(timeoutSec int) string {
	if timeoutSec < 1 {
		timeoutSec = 1
	}
	if timeoutSec > 25 {
		timeoutSec = 25 // stay inside the relay answer window
	}
	deadline := time.Now().Add(time.Duration(timeoutSec) * time.Second)
	for {
		if cmd := a.nextMuseCommand(); cmd != "" {
			return cmd
		}
		remain := time.Until(deadline)
		if remain <= 0 {
			return ""
		}
		a.museMu.Lock()
		if a.museQueueNotify == nil {
			a.museQueueNotify = make(chan struct{})
		}
		ch := a.museQueueNotify
		a.museMu.Unlock()
		tick := 250 * time.Millisecond
		if remain < tick {
			tick = remain
		}
		select {
		case <-ch:
		case <-time.After(tick):
		}
	}
}
