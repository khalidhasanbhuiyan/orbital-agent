package llm

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"orbital-agent/internal/config"
)

// Real-model verification, gated: ORBITAL_TEST_GGUF=/path/model.gguf
// ORBITAL_LLAMA_SERVER=/path/llama-server go test ./internal/llm/ -run RealGGUF -v
func TestRealGGUFChatStreamStopUnload(t *testing.T) {
	model := os.Getenv("ORBITAL_TEST_GGUF")
	if model == "" || os.Getenv("ORBITAL_LLAMA_SERVER") == "" {
		t.Skip("set ORBITAL_TEST_GGUF + ORBITAL_LLAMA_SERVER for real model test")
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := NewManager(config.NewStoreAt(t.TempDir()), 16)
	m.root = t.TempDir()
	base, err := m.AddOwn(model)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("added %s selected=%s", base, m.SelectedFile())
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	for _, q := range []string{
		"Reply with ONLY JSON {\"reply\":\"hello\",\"steps\":[]}",
		"তুমি কেমন আছো? Reply with ONLY JSON {\"reply\":\"ভালো আছি\",\"steps\":[]}",
		"tumi kemon acho? Reply with ONLY JSON {\"reply\":\"valo achi\",\"steps\":[]}",
	} {
		tokens := 0
		raw, err := m.ChatStream(ctx, "You are Orbital. JSON only.", nil, q, func(string) { tokens++ })
		if err != nil {
			t.Fatalf("chat %q: %v", q, err)
		}
		t.Logf("Q=%q tokens=%d raw=%q", q, tokens, raw)
		if strings.TrimSpace(raw) == "" || tokens == 0 {
			t.Fatal("empty streamed reply")
		}
	}
	if m.LoadedFile() != base {
		t.Fatalf("loaded=%q want %q", m.LoadedFile(), base)
	}
	// Stop cancels generation.
	sctx, scancel := context.WithCancel(context.Background())
	go func() { time.Sleep(300 * time.Millisecond); scancel() }()
	_, err = m.ChatStream(sctx, "sys", nil,
		"Write a very long story about a robot, at least 2000 words.", nil)
	t.Logf("stop err=%v", err)
	// Unload frees the sidecar.
	m.Unload()
	if m.LoadedFile() != "" {
		t.Fatal("still loaded after unload")
	}
	// Delete frees space.
	if err := m.Delete(base); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(m.ModelsDir(), base)); !os.IsNotExist(err) {
		t.Fatal("model remains after delete")
	}
}
