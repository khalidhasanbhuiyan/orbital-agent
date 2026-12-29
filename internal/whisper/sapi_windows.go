//go:build windows

package whisper

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// sapiTranscribe uses the offline Windows Speech recognizer via
// PowerShell/System.Speech as a cloud-free fallback when whisper
// returns no words. Audio stays on the laptop.
func sapiTranscribe(ctx context.Context, wav []byte, lang string) (string, error) {
	processed, _, err := ProcessWAV(wav, true)
	if err != nil {
		processed = wav
	}
	dir, err := os.MkdirTemp("", "orbital-sapi-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "audio.wav")
	if err := os.WriteFile(path, processed, 0o600); err != nil {
		return "", err
	}
	culture := "en-US"
	if lang == "bn" {
		culture = "bn-BD"
	}
	script := `[Console]::OutputEncoding=[System.Text.Encoding]::UTF8;$ErrorActionPreference='Stop';` +
		`Add-Type -AssemblyName System.Speech;` +
		`$recs=[System.Speech.Recognition.SpeechRecognitionEngine]::InstalledRecognizers();` +
		`$r=$recs | Where-Object { $_.Culture.Name -eq '` + culture + `' } | Select-Object -First 1;` +
		`if(-not $r){ $r=$recs | Select-Object -First 1 };` +
		`if(-not $r){ throw 'no recognizer installed' };` +
		`$e=New-Object System.Speech.Recognition.SpeechRecognitionEngine($r);` +
		`$e.LoadGrammar((New-Object System.Speech.Recognition.DictationGrammar));` +
		`$e.SetInputToWaveFile('` + strings.ReplaceAll(path, "'", "''") + `');` +
		`$res=$e.Recognize(); if($res){ $res.Text }`
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second) // parent ctx: Stop kills SAPI too
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	hideWindow(cmd)
	out, err := cmd.Output()
	text := strings.TrimSpace(string(out))
	if err != nil || text == "" {
		return "", errors.New("sapi recognizer returned no words")
	}
	return text, nil
}
