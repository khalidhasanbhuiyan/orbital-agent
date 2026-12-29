package voice

import (
	"errors"
	"strings"
	"sync"
	"time"
)

// VoiceInfo describes an installed local OS voice.
type VoiceInfo struct {
	Name    string `json:"name"`
	Culture string `json:"culture"`
	Engine  string `json:"engine"`
}

// ListenResult holds text captured from offline microphone recognition.
type ListenResult struct {
	OK      bool   `json:"ok"`
	Text    string `json:"text"`
	Engine  string `json:"engine"`
	Message string `json:"message,omitempty"`
}

// ErrNoBanglaVoice: distinct outcome so UI can warn, not silently speak
// Bangla text with an English voice.
var ErrNoBanglaVoice = errors.New("no Bangla voice installed in Windows")

var (
	bnVoiceMu    sync.Mutex
	bnVoiceCache bool
	bnVoiceAt    time.Time
)

// BanglaVoiceAvailable (cached 5m; ListVoices shells out on Windows).
func BanglaVoiceAvailable() bool {
	bnVoiceMu.Lock()
	if time.Since(bnVoiceAt) < 5*time.Minute && !bnVoiceAt.IsZero() {
		v := bnVoiceCache
		bnVoiceMu.Unlock()
		return v
	}
	bnVoiceMu.Unlock()
	ok := false
	for _, v := range ListVoices() {
		if strings.HasPrefix(strings.ToLower(v.Culture), "bn") {
			ok = true
		}
	}
	bnVoiceMu.Lock()
	bnVoiceCache, bnVoiceAt = ok, time.Now()
	bnVoiceMu.Unlock()
	return ok
}
