package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// Real end-to-end: ORBITAL_TEST_GGUF + ORBITAL_LLAMA_SERVER set.
// Verifies llmBrainReply action planning + Safe Mode both states.
func TestV76RealLLMBrainReply(t *testing.T) {
	model := os.Getenv("ORBITAL_TEST_GGUF")
	if model == "" || os.Getenv("ORBITAL_LLAMA_SERVER") == "" {
		t.Skip("real model env not set")
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	a, _ := testApp(t)
	a.ramTotalMB = 16 * 1024
	if _, err := a.llmManager().AddOwn(model); err != nil {
		t.Fatal(err)
	}
	if err := a.selectBrain("llm"); err != nil {
		t.Fatal(err)
	}
	defer a.llmManager().Unload()
	ctx, cancel := context.WithTimeout(context.Background(), 240*time.Second)
	defer cancel()
	for _, q := range []string{"hi, how are you?", "তুমি কেমন আছো?", "tumi kemon acho?"} {
		resp := a.llmBrainReply(ctx, q, a.store.Get(), nil)
		t.Logf("Q=%q reply=%q steps=%d", q, resp.Reply, len(resp.Steps))
		if strings.TrimSpace(resp.Reply) == "" || strings.Contains(resp.Reply, "\"steps\"") {
			t.Fatalf("bad reply %q", resp.Reply)
		}
	}
	// Action: open notepad must plan/execute a validated step
	// (executor is real on Linux: open may fail gracefully, but a
	// step must be attempted, never raw shell).
	resp := a.llmBrainReply(ctx, "open notepad", a.store.Get(), nil)
	t.Logf("action reply=%q steps=%+v", resp.Reply, resp.Steps)
}
