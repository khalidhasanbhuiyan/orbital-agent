//go:build darwin

package voice

import (
	"os/exec"
	"strings"
	"sync"
)

var (
	sayMu  sync.Mutex
	sayCmd *exec.Cmd
)

func Stop() {
	sayMu.Lock()
	defer sayMu.Unlock()
	if sayCmd != nil && sayCmd.Process != nil {
		_ = sayCmd.Process.Kill()
		sayCmd = nil
	}
}

// Speak uses macOS built-in `say` (offline, Bangla voice if installed).
func Speak(text, lang string) error {
	clean := strings.TrimSpace(text)
	if clean == "" {
		return nil
	}
	Stop()
	args := []string{}
	if lang == "bn" {
		args = append(args, "-v", "Lekha") // Bangla voice on macOS; falls back if absent
	}
	args = append(args, clean)
	cmd := exec.Command("say", args...)
	if err := cmd.Start(); err != nil {
		// Voice missing: retry with default voice.
		cmd = exec.Command("say", clean)
		if err := cmd.Start(); err != nil {
			return err
		}
	}
	sayMu.Lock()
	sayCmd = cmd
	sayMu.Unlock()
	return nil
}

func ListVoices() []VoiceInfo {
	return []VoiceInfo{
		{Name: "macOS Say (EN)", Culture: "en-US", Engine: "say"},
		{Name: "macOS Say (বাংলা Lekha)", Culture: "bn-BD", Engine: "say"},
		{Name: "Web Speech (EN/Bangla)", Culture: "en-US", Engine: "web-speech"},
	}
}

func ListenOnce(lang string, timeoutSec int) ListenResult {
	return ListenResult{OK: false, Engine: "web-speech",
		Message: "Use the live microphone button in the pill (WKWebView mic, grant Microphone permission)."}
}
