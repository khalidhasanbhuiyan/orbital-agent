package config

import (
	"os"
	"path/filepath"
	"testing"
)

// Old (v4.3) config fixture: every existing setting must persist
// unchanged across the v4.4 update; new fields default safely.
func TestOldConfigMigrationPreservesSettings(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	old := `{"language":"bn","theme":"normal","glassOpacity":70,"voiceEnabled":false,
	"voiceEngine":"whisper","safeMode":false,"screenFps":3,"screenQuality":50,
	"screenMaxWidth":800,"museEnabled":true,"useLocalLlm":true,
	"localLlmEndpoint":"http://127.0.0.1:11434","localLlmModel":"llama",
	"autoCheckUpdates":false,"actionSpeed":"fast","customInstructions":"be brief",
	"guideMode":true,"firstRunCompleted":true,"voiceLang":"en","screenUserSet":true,
	"aiActiveProvider":"openrouter","aiProviders":{"openrouter":{"baseUrl":"https://openrouter.ai/api/v1","model":"x","connected":true}}}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Store{path: path, cfg: Default()}
	if err := s.Load(); err != nil {
		t.Fatal(err)
	}
	c := s.Get()
	if c.Language != "bn" || c.Theme != "normal" || c.GlassOpacity != 70 || c.VoiceEnabled ||
		c.SafeMode || c.ScreenFPS != 3 || c.ScreenQuality != 50 || c.ScreenMaxWidth != 800 ||
		!c.UseLocalLLM || c.LocalLLMModel != "llama" || c.AutoCheckUpdates ||
		c.ActionSpeed != "fast" || c.CustomInstructions != "be brief" || !c.GuideMode ||
		c.VoiceLang != "auto" || !c.ScreenUserSet || c.AIActiveProvider != "openrouter" ||
		!c.AIProviders["openrouter"].Connected {
		t.Fatalf("settings changed across migration: %+v", c)
	}
	if c.WakeWord || c.WakeConsent {
		t.Fatal("wake word must default off/no-consent")
	}
	if Version != "7.28.14" {
		t.Fatalf("version %s", Version)
	}
	// Clone isolation: mutating returned map must not affect store.
	c.AIProviders["openrouter"] = AIProviderConfig{Connected: false}
	if !s.Get().AIProviders["openrouter"].Connected {
		t.Fatal("Get must clone map")
	}
	// Atomic save leaves no temp files.
	if _, err := s.Update(func(c *Config) { c.Theme = "glass" }); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".tmp" {
			t.Fatalf("temp left behind %s", e.Name())
		}
	}
}

// v6.3: brainSelection-only old config must survive migration
// (aiActiveProvider empty/default must not overwrite manual choice).
func TestBrainSelectionMigrationV63(t *testing.T) {
	c := Default()
	c.BrainSelection = "muse"
	c.AIActiveProvider = ""
	validateV3(&c)
	if c.BrainSelection != "muse" || c.AIActiveProvider != "muse" {
		t.Fatalf("migration lost muse: %+v", c)
	}
	c2 := Default()
	c2.BrainSelection = ""
	c2.AIActiveProvider = "openrouter"
	validateV3(&c2)
	if c2.BrainSelection != "openrouter" {
		t.Fatalf("old provider not migrated: %+v", c2)
	}
	c3 := Default()
	c3.BrainSelection = "muse"
	c3.AIActiveProvider = "orbital" // diverged mirror
	validateV3(&c3)
	if c3.BrainSelection != "muse" || c3.AIActiveProvider != "muse" {
		t.Fatalf("manual choice must win over mirror: %+v", c3)
	}
}

// v6.3 voice mode switching persistence/migration.
func TestVoiceModeSwitching(t *testing.T) {
	c := Default()
	if c.VoiceMode != "manual" {
		t.Fatalf("default manual, got %q", c.VoiceMode)
	}
	c.VoiceMode, c.WakeConsent = "wake", true
	validateV3(&c)
	if !c.WakeWord {
		t.Fatal("wake mode enables wake word with consent")
	}
	c.VoiceMode = "manual"
	validateV3(&c)
	if c.WakeWord {
		t.Fatal("manual mode mic/wake fully off")
	}
	c2 := Default()
	c2.VoiceMode, c2.WakeWord, c2.WakeConsent = "", true, true
	validateV3(&c2)
	if c2.VoiceMode != "wake" {
		t.Fatal("old wakeWord migrates to wake mode")
	}
	c3 := Default()
	c3.VoiceMode, c3.WakeConsent = "wake", false
	validateV3(&c3)
	if c3.WakeWord {
		t.Fatal("wake without consent never on")
	}
}
