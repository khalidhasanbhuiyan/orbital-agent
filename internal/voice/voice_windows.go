//go:build windows

package voice

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

var (
	speakMu     sync.Mutex
	activeSpeak *exec.Cmd
	speakGen    int64
	speakCancel context.CancelFunc
)

// Stop cancels any currently playing native TTS speech.
func Stop() {
	speakMu.Lock()
	speakGen++
	cancel := speakCancel
	speakCancel = nil
	cmd := activeSpeak
	activeSpeak = nil
	speakMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

// Speak runs native offline Windows SAPI/SpeechSynthesizer with zero API key.
// Text is passed via environment variable to avoid any shell/script injection.
func Speak(text, lang string) error {
	clean := strings.TrimSpace(text)
	if clean == "" {
		return nil
	}
	if len([]rune(clean)) > 600 {
		clean = string([]rune(clean)[:600])
	}
	if lang == "bn" && !BanglaVoiceAvailable() {
		return ErrNoBanglaVoice
	}
	Stop()

	script := `
Add-Type -AssemblyName System.Speech
$synth = New-Object System.Speech.Synthesis.SpeechSynthesizer
$synth.SetOutputToDefaultAudioDevice()
$synth.Rate = 0
$synth.Volume = 100
$lang = $env:ORBITAL_SPEAK_LANG
if ($lang -eq 'bn') {
  $bn = $synth.GetInstalledVoices() | Where-Object { $_.VoiceInfo.Culture.Name -like 'bn-*' } | Select-Object -First 1
  if ($bn) { $synth.SelectVoice($bn.VoiceInfo.Name) }
} else {
  $en = $synth.GetInstalledVoices() | Where-Object { $_.VoiceInfo.Culture.Name -like 'en-*' } | Select-Object -First 1
  if ($en) { $synth.SelectVoice($en.VoiceInfo.Name) }
}
$synth.Speak($env:ORBITAL_SPEAK_TEXT)
`
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Env = append(cmd.Environ(),
		"ORBITAL_SPEAK_TEXT="+clean,
		"ORBITAL_SPEAK_LANG="+lang,
	)

	speakMu.Lock()
	gen := speakGen
	activeSpeak = cmd
	speakCancel = cancel
	speakMu.Unlock()

	err := cmd.Run()

	speakMu.Lock()
	if activeSpeak == cmd {
		activeSpeak = nil
		speakCancel = nil
	}
	stopped := speakGen != gen
	speakMu.Unlock()
	if stopped {
		return nil // Stop() interrupted speech on purpose
	}
	return err
}

// ListVoices returns installed native Windows SpeechSynthesizer voices.
func ListVoices() []VoiceInfo {
	script := `
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
Add-Type -AssemblyName System.Speech
$s = New-Object System.Speech.Synthesis.SpeechSynthesizer
$out = $s.GetInstalledVoices() | ForEach-Object {
  [PSCustomObject]@{ name = $_.VoiceInfo.Name; culture = $_.VoiceInfo.Culture.Name; engine = 'windows-sapi' }
}
@($out) | ConvertTo-Json -Compress
`
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	data, err := cmd.Output()
	if err != nil {
		return nil
	}
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return nil
	}
	var list []VoiceInfo
	if err := json.Unmarshal([]byte(trimmed), &list); err != nil {
		var single VoiceInfo
		if err2 := json.Unmarshal([]byte(trimmed), &single); err2 == nil {
			return []VoiceInfo{single}
		}
		return nil
	}
	return list
}

// ListenOnce uses native offline Windows Speech Recognition for one short utterance.
func ListenOnce(lang string, timeoutSec int) ListenResult {
	if timeoutSec < 3 || timeoutSec > 20 {
		timeoutSec = 8
	}
	script := `
try {
  Add-Type -AssemblyName System.Speech
  $rec = New-Object System.Speech.Recognition.SpeechRecognitionEngine
  $rec.LoadGrammar((New-Object System.Speech.Recognition.DictationGrammar))
  $rec.SetInputToDefaultAudioDevice()
  $ts = [TimeSpan]::FromSeconds([int]$env:ORBITAL_LISTEN_SEC)
  $res = $rec.Recognize($ts)
  if ($res -and $res.Text) {
    Write-Output $res.Text
  }
} catch {
  Write-Error $_.Exception.Message
  exit 1
}
`
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSec+4)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Env = append(cmd.Environ(), "ORBITAL_LISTEN_SEC="+itoa(timeoutSec))
	out, err := cmd.CombinedOutput()
	txt := strings.TrimSpace(string(out))
	if err != nil {
		return ListenResult{
			OK:      false,
			Engine:  "windows-sapi",
			Message: "Native offline mic unavailable (" + txt + "). Using live browser voice mode.",
		}
	}
	if txt == "" {
		return ListenResult{
			OK:      false,
			Engine:  "windows-sapi",
			Message: "No speech detected.",
		}
	}
	return ListenResult{OK: true, Text: txt, Engine: "windows-sapi"}
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var b [12]byte
	i := len(b)
	for v > 0 {
		i--
		b[i] = byte('0' + v%10)
		v /= 10
	}
	return string(b[i:])
}
