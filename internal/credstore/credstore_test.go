package credstore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMemoryAndFileStore(t *testing.T) {
	m := NewMemory()
	if err := m.Set("ai:openai", "secret1"); err != nil {
		t.Fatal(err)
	}
	if v, ok := m.Get("ai:openai"); !ok || v != "secret1" {
		t.Fatal("memory get")
	}
	_ = m.Delete("ai:openai")
	if m.Has("ai:openai") {
		t.Fatal("memory delete")
	}

	dir := t.TempDir()
	f := NewFile(dir)
	if err := f.Set("ai:openrouter", "secret2"); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(dir, "credentials.json"))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("perm %v want 0600", st.Mode().Perm())
	}
	data, _ := os.ReadFile(filepath.Join(dir, "credentials.json"))
	if strings.Contains(string(data), `"ai:openrouter": "secret2"`) && BackendName != "file-0600 (dev/mock; Windows exe uses DPAPI)" {
		t.Fatal("plaintext on DPAPI backend")
	}
	if v, ok := NewFile(dir).Get("ai:openrouter"); !ok || v != "secret2" {
		t.Fatal("file roundtrip")
	}
}

func TestCorruptQuarantine(t *testing.T) {
	dir := t.TempDir()
	s := NewFile(dir)
	if err := s.Set("a", "secret-a"); err != nil {
		t.Fatal(err)
	}
	// Corrupt the file: load must quarantine, not silently empty-overwrite.
	if err := os.WriteFile(s.path, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = s.load()
	if _, err := os.Stat(s.path + ".corrupt"); err != nil {
		t.Fatal("corrupt file must be quarantined")
	}
	if err := s.Set("b", "secret-b"); err != nil {
		t.Fatal(err)
	}
	if v, ok := s.Get("b"); !ok || v != "secret-b" {
		t.Fatal("store works after quarantine")
	}
}
