//go:build darwin

package credstore

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os/exec"
	"strings"
	"sync"
)

// macOS Keychain backend (v7.21): a random AES-256 key lives in the
// login Keychain (service io.github.khalidhasanbhuiyan.orbital-agent);
// credential values on disk are AES-GCM ciphertext only. Previously
// Mac used the dev file-0600 identity mock — secrets were readable
// by any process running as the user.
const BackendName = "macOS Keychain (AES-GCM, key in login keychain)"

const keychainService = "io.github.khalidhasanbhuiyan.orbital-agent"
const keychainAccount = "credstore-key"

var (
	keyOnce sync.Once
	keyVal  []byte
	keyErr  error
)

func keychainKey() ([]byte, error) {
	keyOnce.Do(func() {
		out, err := exec.Command("security", "find-generic-password",
			"-s", keychainService, "-a", keychainAccount, "-w").Output()
		if err == nil {
			keyVal, keyErr = base64.StdEncoding.DecodeString(strings.TrimSpace(string(out)))
			if keyErr == nil && len(keyVal) == 32 {
				return
			}
			// A key exists but is unreadable: generating a new one
			// would permanently orphan every stored credential.
			keyVal, keyErr = nil, errors.New("macOS Keychain credential key is damaged; not overwriting it")
			return
		}
		keyVal = make([]byte, 32)
		if _, err := rand.Read(keyVal); err != nil {
			keyErr = err
			return
		}
		enc := base64.StdEncoding.EncodeToString(keyVal)
		if err := exec.Command("security", "add-generic-password",
			"-s", keychainService, "-a", keychainAccount, "-w", enc, "-U").Run(); err != nil {
			keyErr = errors.New("macOS Keychain unavailable: " + err.Error())
			keyVal = nil
			return
		}
		keyErr = nil
	})
	return keyVal, keyErr
}

func protect(b []byte) ([]byte, error) {
	key, err := keychainKey()
	if err != nil {
		return nil, err // never fall back to plaintext
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	sealed := gcm.Seal(nonce, nonce, b, nil)
	return append([]byte("kc1:"), sealed...), nil
}

func unprotect(b []byte) ([]byte, error) {
	if !strings.HasPrefix(string(b), "kc1:") {
		// Legacy file-0600 value: return as-is once; next Set
		// re-encrypts under the Keychain key.
		return append([]byte(nil), b...), nil
	}
	key, err := keychainKey()
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	raw := b[4:]
	if len(raw) < gcm.NonceSize() {
		return nil, errors.New("credential ciphertext too short")
	}
	return gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], nil)
}
