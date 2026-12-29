package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"orbital-agent/internal/config"
)

// v7.7: a model already on this PC (previous install) is
// auto-detected and shown ready after reinstall — no re-download,
// no manual re-select, and no weights loaded at startup while
// another brain is selected (idle RAM).

func v77WriteGGUF(t *testing.T, path, name string) {
	t.Helper()
	var b []byte
	u32 := func(v uint32) { var x [4]byte; binary.LittleEndian.PutUint32(x[:], v); b = append(b, x[:]...) }
	u64 := func(v uint64) { var x [8]byte; binary.LittleEndian.PutUint64(x[:], v); b = append(b, x[:]...) }
	str := func(s string) { u64(uint64(len(s))); b = append(b, s...) }
	b = append(b, []byte("GGUF")...)
	u32(3)
	u64(0)
	u64(2)
	str("general.architecture")
	u32(8)
	str("qwen2")
	str("general.name")
	u32(8)
	str(name)
	b = append(b, make([]byte, 1<<20)...)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func v77LLMOption(t *testing.T, a *app) brainOption {
	t.Helper()
	for _, o := range a.brainSelector()["options"].([]brainOption) {
		if o.ID == "llm" {
			return o
		}
	}
	t.Fatal("llm option missing")
	return brainOption{}
}

func TestV77LLMExistingModelAutoReadyAfterReinstall(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	dataHome := filepath.Join(home, "data")
	t.Setenv("XDG_DATA_HOME", dataHome)
	// Canonical models dir from a previous install; fresh config.
	v77WriteGGUF(t, filepath.Join(dataHome, "Orbital", "models", "mine.gguf"), "Mine")

	a, _ := testApp(t)
	opt := v77LLMOption(t, a)
	if !opt.Connected || opt.Status != "ready" || opt.Model != "mine.gguf" {
		t.Fatalf("existing model not auto-ready: %+v", opt)
	}
	if got := a.store.Get().LLMModelFile; got != "mine.gguf" {
		t.Fatalf("auto-selection not persisted: %q", got)
	}
	if a.llmManager().LoadedFile() != "" {
		t.Fatal("model must not load at startup while Orbital brain is selected")
	}
	st := a.llmManager().Status()
	if st["modelReady"] != true || st["usableModel"] != "mine.gguf" {
		t.Fatalf("status not ready: %v", st["modelReady"])
	}
}

func TestV77LLMCorruptSelectedNotReady(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	dataHome := filepath.Join(home, "data")
	t.Setenv("XDG_DATA_HOME", dataHome)
	models := filepath.Join(dataHome, "Orbital", "models")
	if err := os.MkdirAll(models, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(models, "bad.gguf"),
		[]byte("GGUF truncated"), 0o644); err != nil {
		t.Fatal(err)
	}
	a, _ := testApp(t)
	if _, err := a.store.Update(func(c *config.Config) {
		c.LLMModelFile = "bad.gguf"
	}); err != nil {
		t.Fatal(err)
	}
	opt := v77LLMOption(t, a)
	if opt.Connected || opt.Status == "ready" {
		t.Fatalf("corrupt model must not read ready: %+v", opt)
	}
	if !strings.Contains(opt.Hint, "Download a model") &&
		!strings.Contains(opt.Hint, "damaged") {
		t.Fatalf("hint should explain next step: %q", opt.Hint)
	}
}
