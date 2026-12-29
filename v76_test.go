package main

import (
	"context"
	"os"
	"strings"
	"testing"

	"orbital-agent/internal/config"
)

// v7.6 Local LLM (GGUF): exclusive routing, honest no-model error,
// Safe Mode in prompt, salvage, selector option, UI manager present.
func TestV76LLMExclusiveAndHonest(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a, _ := testApp(t)
	defer func() { _ = a.selectBrain("orbital") }()
	if err := a.selectBrain("llm"); err != nil {
		t.Fatalf("llm must be selectable: %v", err)
	}
	if a.ai.Selection() != "llm" {
		t.Fatal("selection not llm")
	}
	cfg := a.store.Get()
	resp := a.llmBrainReply(context.Background(), "open notepad", cfg, nil)
	if resp.Engine != "local-llm" || !strings.Contains(resp.Reply, "No local model") {
		t.Fatalf("no-model reply must be honest, no local fallback: %+v", resp)
	}
	if len(resp.Steps) != 0 {
		t.Fatal("no-model must not execute steps")
	}
	// Selector includes llm option after orbital.
	sel := a.brainSelector()
	opts := sel["options"].([]brainOption)
	found := -1
	for i, o := range opts {
		if o.ID == "llm" {
			found = i
			if o.Kind != "llm" || !o.Selectable {
				t.Fatalf("llm option %+v", o)
			}
		}
	}
	if found != 1 {
		t.Fatalf("llm option index %d, want 1 (after Orbital)", found)
	}
	// processOpts never routes llm to a remote provider.
	opts2 := a.processOpts(cfg)
	if opts2.RemoteSelected {
		t.Fatal("llm must not be remote-selected")
	}
	if r := opts2.RemoteChat("s", "u"); r.Attempted {
		t.Fatal("llm RemoteChat must not attempt provider")
	}
}

func TestV76SafeModePromptAndSalvage(t *testing.T) {
	on := llmSystemPrompt(config.Config{SafeMode: true})
	off := llmSystemPrompt(config.Config{SafeMode: false})
	if !strings.Contains(on, "Safe Mode is ON") || !strings.Contains(off, "Safe Mode is OFF") {
		t.Fatal("safe mode must be in llm prompt")
	}
	if !strings.Contains(off, "unrestricted lawful") {
		t.Fatal("safe OFF unrestricted lawful missing")
	}
	if got := salvageReplyField(`{"reply":"hello","steps}`); got != "hello" {
		t.Fatalf("salvage=%q", got)
	}
	if got := salvageReplyField(`{"reply":"ভালো আছি","steps":""}`); got != "ভালো আছি" {
		t.Fatalf("salvage bn=%q", got)
	}
}

func TestV76UIManagerAndStreaming(t *testing.T) {
	html, _ := os.ReadFile("internal/web/static/index.html")
	js, _ := os.ReadFile("internal/web/static/app.js")
	i18n, _ := os.ReadFile("internal/web/static/i18n.js")
	for _, want := range []string{"llmBox", "llmCatalog", "llmInstalled", "llmAddPath"} {
		if !strings.Contains(string(html), want) {
			t.Fatalf("index.html missing %s", want)
		}
	}
	for _, want := range []string{"/api/llm/status", "/api/llm/download", "/api/chat/stream", "consent: true"} {
		if !strings.Contains(string(js), want) {
			t.Fatalf("app.js missing %s", want)
		}
	}
	if !strings.Contains(string(i18n), "brain_llm") || !strings.Contains(string(i18n), "brain_short_llm") {
		t.Fatal("i18n llm keys missing")
	}
}
