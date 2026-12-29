//go:build !windows && !darwin

package voice

import (
	"os/exec"
	"strings"
)

func Stop() {}

func Speak(text, lang string) error {
	clean := strings.TrimSpace(text)
	if clean == "" {
		return nil
	}
	if bin, err := exec.LookPath("espeak-ng"); err == nil {
		v := "en"
		if lang == "bn" {
			v = "bn"
		}
		return exec.Command(bin, "-v", v, clean).Start()
	}
	return nil
}

func ListVoices() []VoiceInfo {
	return []VoiceInfo{
		{Name: "Browser / Local Speech (EN)", Culture: "en-US", Engine: "web-speech"},
		{Name: "Browser / Local Speech (বাংলা)", Culture: "bn-BD", Engine: "web-speech"},
	}
}

func ListenOnce(lang string, timeoutSec int) ListenResult {
	return ListenResult{
		OK:      false,
		Engine:  "web-speech",
		Message: "Native Windows SAPI activates inside OrbitalAgent.exe; use the live browser microphone button here.",
	}
}
