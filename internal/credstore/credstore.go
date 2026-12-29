// Package credstore stores AI provider secrets (API keys, OAuth tokens).
// On Windows values are encrypted with DPAPI (CryptProtectData, per-user)
// before touching disk; the file only ever holds ciphertext. On other OSes
// (dev/test) a 0600 file is used and clearly labelled a mock — production
// is the Windows exe. Secrets are never returned to the UI or logged.
package credstore

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Store is the credential abstraction (DPAPI on Windows, file/mock in tests).
type Store interface {
	Get(ref string) (string, bool)
	Set(ref, value string) error
	Delete(ref string) error
	Has(ref string) bool
}

// MemoryStore is the test mock.
type MemoryStore struct {
	mu sync.Mutex
	m  map[string]string
}

func NewMemory() *MemoryStore { return &MemoryStore{m: map[string]string{}} }
func (s *MemoryStore) Get(ref string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[ref]
	return v, ok && v != ""
}
func (s *MemoryStore) Set(ref, value string) error {
	if strings.TrimSpace(ref) == "" {
		return errors.New("empty credential ref")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[ref] = value
	return nil
}
func (s *MemoryStore) Delete(ref string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, ref)
	return nil
}
func (s *MemoryStore) Has(ref string) bool { _, ok := s.Get(ref); return ok }

// FileStore persists ref -> protected(value) as JSON, atomically, 0600.
type FileStore struct {
	mu   sync.Mutex
	path string
}

func NewFile(dir string) *FileStore {
	return &FileStore{path: filepath.Join(dir, "credentials.json")}
}

func (s *FileStore) load() map[string]string {
	m, _ := s.loadErr()
	return m
}

// loadErr distinguishes missing (first run) from unreadable/corrupt,
// so a saved pairing is never silently replaced with a new one.
func (s *FileStore) loadErr() (map[string]string, error) {
	out := map[string]string{}
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return out, err
	}
	if err := json.Unmarshal(data, &out); err != nil {
		_ = os.Rename(s.path, s.path+".corrupt")
		return map[string]string{}, err
	}
	if out == nil {
		out = map[string]string{}
	}
	return out, nil
}

// GetErr: ok=false+err=nil means simply not saved; err!=nil means
// saved data exists but cannot be read/decrypted.
func (s *FileStore) GetErr(ref string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.loadErr()
	if err != nil {
		return "", false, err
	}
	enc, ok := m[ref]
	if !ok || enc == "" {
		return "", false, nil
	}
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return "", false, err
	}
	plain, err := unprotect(raw)
	if err != nil {
		return "", false, err
	}
	return string(plain), true, nil
}

func (s *FileStore) save(m map[string]string) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(s.path), ".cred-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmp, 0o600)
	// os.Rename replaces the destination atomically (MoveFileEx
	// REPLACE_EXISTING on Windows): no remove-then-rename window
	// where a crash loses every saved credential.
	return os.Rename(tmp, s.path)
}

func (s *FileStore) Get(ref string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	enc, ok := s.load()[ref]
	if !ok || enc == "" {
		return "", false
	}
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return "", false
	}
	plain, err := unprotect(raw)
	if err != nil {
		return "", false
	}
	return string(plain), true
}

func (s *FileStore) Set(ref, value string) error {
	if strings.TrimSpace(ref) == "" || value == "" {
		return errors.New("empty credential")
	}
	blob, err := protect([]byte(value))
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.load()
	m[ref] = base64.StdEncoding.EncodeToString(blob)
	return s.save(m)
}

func (s *FileStore) Delete(ref string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.load()
	delete(m, ref)
	return s.save(m)
}

func (s *FileStore) Has(ref string) bool { _, ok := s.Get(ref); return ok }

// Refs lists stored refs (names only, never values) — for diagnostics/tests.
func (s *FileStore) Refs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for k := range s.load() {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
