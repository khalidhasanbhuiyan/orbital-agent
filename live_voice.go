package main

import (
	"net/http"

	"orbital-agent/internal/system"
	"orbital-agent/internal/voice"
)

// v7.15 Live Voice: a live-call mode in the web UI (persistent mic,
// continuous listening, barge-in over TTS). The server keeps the
// honest session state so Stop/wake/UI-sync all agree: while Live
// Voice owns the mic, the wake word never opens a second mic, and
// Stop (stopAll) always ends the session. Brain routing is unchanged:
// every utterance goes through /api/chat (or /api/chat/stream for the
// Local LLM), so the exclusive brain selector, Safe Mode approval
// tiers, file attachments and exact-obedience guards apply as-is.

func (a *app) liveVoiceRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/voice/live", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			writeJSON(w, map[string]any{"ok": true, "liveVoice": a.liveVoiceOn.Load()})
			return
		}
		if !postOnly(w, r) {
			return
		}
		var req struct {
			On bool `json:"on"`
		}
		if !decode(w, r, &req) {
			return
		}
		if req.On {
			if a.stoppedReply(w) {
				return
			}
			a.markActive()
			a.liveVoiceOn.Store(true)
			if system.IsStopped() {
				// Stop raced this request: stopAll sets the stopped
				// latch before clearing liveVoiceOn, so re-checking
				// after the store closes the window where Live Voice
				// stayed on (mic owned, wake suppressed) after Stop.
				a.liveVoiceOn.Store(false)
				a.stoppedReply(w)
				return
			}
		} else {
			a.liveVoiceOn.Store(false)
			voice.Stop() // ending the call cuts any speech at once
		}
		writeJSON(w, map[string]any{"ok": true, "liveVoice": a.liveVoiceOn.Load(),
			"stopped": system.IsStopped()})
	})
}
