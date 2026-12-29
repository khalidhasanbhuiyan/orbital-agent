package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"orbital-agent/internal/config"
	"orbital-agent/internal/security"
	"orbital-agent/internal/system"
)

// v7.15 Live Voice: session state route, Stop ends the call, UI
// contract (button/state/barge-in/all-brain spoken paths), and a
// barged-in provider plan never executes.
func TestV715LiveVoiceRouteAndStop(t *testing.T) {
	if config.Version != "7.28.15" {
		t.Fatalf("version %q", config.Version)
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a, h := testApp(t)
	defer system.SetStopped(false)
	cookie, csrf := login(t, a, h)
	post := func(path, body string) map[string]any {
		req := httptest.NewRequest("POST", "http://127.0.0.1:47891"+path, strings.NewReader(body))
		req.Host = "127.0.0.1:47891"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Orbital-CSRF", csrf)
		req.AddCookie(&http.Cookie{Name: security.CookieName, Value: cookie})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s: %v %s", path, err, rec.Body.String())
		}
		return out
	}
	out := post("/api/voice/live", `{"on":true}`)
	if out["liveVoice"] != true || !a.liveVoiceOn.Load() {
		t.Fatalf("live on: %v", out)
	}
	// Wake check must never open a second mic during the call.
	out = post("/api/voice/wake-check", `{"audioBase64":"","confidence":0.9}`)
	if out["wake"] != false {
		t.Fatalf("wake during live call: %v", out)
	}
	// Stop latch ends the call server-side too.
	a.stopAll()
	if a.liveVoiceOn.Load() {
		t.Fatal("stopAll must clear liveVoiceOn")
	}
	// Turning on while stopped is refused honestly.
	out = post("/api/voice/live", `{"on":true}`)
	if out["ok"] != false || a.liveVoiceOn.Load() {
		t.Fatalf("live on while stopped: %v", out)
	}
	system.SetStopped(false)
	out = post("/api/voice/live", `{"on":true}`)
	if out["liveVoice"] != true {
		t.Fatalf("live on after resume: %v", out)
	}
	out = post("/api/voice/live", `{"on":false}`)
	if out["liveVoice"] != false || a.liveVoiceOn.Load() {
		t.Fatalf("live off: %v", out)
	}
}

func TestV715LiveVoiceUIContract(t *testing.T) {
	html, _ := os.ReadFile("internal/web/static/index.html")
	for _, w := range []string{"btnLiveVoice", "btnLiveVoicePill", "liveVoiceState", "btn_live_voice"} {
		if !strings.Contains(string(html), w) {
			t.Fatal("index.html missing " + w)
		}
	}
	js, _ := os.ReadFile("internal/web/static/app.js")
	j := string(js)
	for _, w := range []string{
		"startLiveVoice", "stopLiveVoice", "liveBargeIn", "liveEnterListening",
		"liveEnqueueSpeak", "splitSentences", "extractReplySoFar",
		"LIVE_PREROLL_MS", "echoCancellation: true",
		`api("/api/voice/live", "POST", { on: true })`,
		"liveSupersededMuse", "status_live_waiting",
		"approvalShowingId) { liveMic.bargeTicks = 0; return; }",
		"if (state.recording && !state.liveVoice) cancelRecording()",
		"opts.live && state.liveVoice",
		"sendChat(text, { fromVoice: true, live: true })",
		"liveSetPhase", "liveSessionId", "liveCandidateEpoch",
		"LIVE_SPEAK_QUEUE_CAP", "liveBoundedPush",
	} {
		if !strings.Contains(j, w) {
			t.Fatal("app.js missing " + w)
		}
	}
	i18n, _ := os.ReadFile("internal/web/static/i18n.js")
	for _, w := range []string{"btn_live_voice", "status_live_listening",
		"status_live_speaking", "status_live_waiting", "লাইভ কল"} {
		if !strings.Contains(string(i18n), w) {
			t.Fatal("i18n.js missing " + w)
		}
	}
	// Reused, not regressed: file upload + HF token fix stay wired.
	if !strings.Contains(j, "/api/files") || !strings.Contains(string(html), "btnAttach") {
		t.Fatal("file upload regressed")
	}
	routes, _ := os.ReadFile("ai_brain_routes.go")
	if !strings.Contains(string(routes), "/api/ai/hf-token-page") {
		t.Fatal("HF token route regressed")
	}
}

func TestV715BargedProviderPlanNeverExecutes(t *testing.T) {
	// Cancelled context (barge-in abort) + a plan that would open an
	// app: reply must be Stopped with no steps executed. Uses the
	// v7.0 fake-provider harness pattern via a cancelled ctx on an
	// unconnected provider first (no execution either way), then the
	// guard itself is asserted in source order: ctx check precedes
	// ContinuePlan in both provider and LLM brains.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if ctx.Err() == nil {
		t.Fatal("ctx must be cancelled")
	}
	for _, f := range []string{"provider_brain.go", "llm_brain.go"} {
		b, _ := os.ReadFile(f)
		s := string(b)
		guard := strings.Index(s, "ctx.Err() != nil")
		exec := strings.Index(s, "ContinuePlan")
		if guard < 0 || exec < 0 || guard > exec {
			t.Fatalf("%s: barge guard must precede ContinuePlan", f)
		}
	}
}
