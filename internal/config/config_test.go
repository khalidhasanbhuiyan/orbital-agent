package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAtomicSaveAndCorruptQuarantine(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	s := NewStore()
	if _, err := s.Update(func(c *Config) { c.Language = "bn" }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "OrbitalAgent", "config.json.tmp")); !os.IsNotExist(err) {
		t.Fatal("tmp file must not remain after atomic save")
	}
	// Corrupt config quarantined, defaults loaded.
	cfgPath := filepath.Join(dir, "OrbitalAgent", "config.json")
	_ = os.WriteFile(cfgPath, []byte("{not json"), 0o600)
	s2 := NewStore()
	if s2.Get().SafeMode != true {
		t.Fatal("corrupt must fall back to safe defaults")
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "OrbitalAgent"))
	found := false
	for _, e := range entries {
		if strings.Contains(e.Name(), ".corrupt-") {
			found = true
		}
	}
	if !found {
		t.Fatal("corrupt config must be quarantined")
	}
	if Version != "7.28.24" {
		t.Fatalf("version %s", Version)
	}
}
