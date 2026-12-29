package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"orbital-agent/internal/config"
)

// Persistent chat history (v7.28.4): recent text survives restart,
// update and New chat. Stored in the config dir (outside install
// folder, so updates never wipe it). Only explicit clear deletes.
type chatHistoryMsg struct {
	Who  string `json:"who"` // user|orbital
	Text string `json:"text"`
	At   int64  `json:"at"`
}

var chatHistMu sync.Mutex

func chatHistoryPath() string {
	return filepath.Join(config.ConfigDir(), "chat-history.json")
}

func loadChatHistory() []chatHistoryMsg {
	b, err := os.ReadFile(chatHistoryPath())
	if err != nil {
		return nil
	}
	var msgs []chatHistoryMsg
	if json.Unmarshal(b, &msgs) != nil {
		return nil
	}
	return msgs
}

func appendChatHistory(who, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if r := []rune(text); len(r) > 4000 {
		text = string(r[:4000])
	}
	chatHistMu.Lock()
	defer chatHistMu.Unlock()
	msgs := loadChatHistory()
	// Dedupe consecutive identical (streaming final + reply paths).
	if n := len(msgs); n > 0 && msgs[n-1].Who == who && msgs[n-1].Text == text {
		return
	}
	msgs = append(msgs, chatHistoryMsg{Who: who, Text: text, At: time.Now().Unix()})
	if len(msgs) > 200 {
		msgs = msgs[len(msgs)-200:]
	}
	b, err := json.Marshal(msgs)
	if err != nil {
		return
	}
	_ = os.MkdirAll(config.ConfigDir(), 0o700)
	tmp := chatHistoryPath() + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, chatHistoryPath())
	}
}

func clearChatHistoryStore() {
	chatHistMu.Lock()
	defer chatHistMu.Unlock()
	_ = os.Remove(chatHistoryPath())
}
