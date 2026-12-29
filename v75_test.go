package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"orbital-agent/internal/brain"
	"orbital-agent/internal/config"
	"orbital-agent/internal/learning"
	"orbital-agent/internal/system"
)

// v7.5 audit + connect + learning + multi-step.
func TestV75ConnectStripAskAndNoForceExpand(t *testing.T) {
	cssB, _ := os.ReadFile("internal/web/static/style.css")
	jsB, _ := os.ReadFile("internal/web/static/app.js")
	css, js := string(cssB), string(jsB)
	// v7.28.1 Arena HUD: ask/pill are HUD only — no model picker or
	// connect strip there; connect surfaces in expanded/big.
	if !strings.Contains(css, `body[data-mode="ask"] .connect-strip`) {
		t.Fatal("connect strip must be hidden in Ask HUD")
	}
	if !strings.Contains(css, `body[data-mode="pill"] .connect-strip`) {
		t.Fatal("connect strip hidden in pill")
	}
	if strings.Contains(js, "connectLights") || strings.Contains(js, "brainSelectHint") {
		t.Fatal("dead connect refs remain")
	}
	if !strings.Contains(js, "connectCopied") || !strings.Contains(js, "connectPollFails") {
		t.Fatal("copy guard / transient poll handling missing")
	}
}

func TestV75LearningCorrectionAndSensitive(t *testing.T) {
	dir := t.TempDir()
	s := learning.New(dir)
	if s.Record("my password is hunter2", "x", "done", "") {
		t.Fatal("sensitive must never record")
	}
	s.Record("open chrom", "open", "failed", "")
	corr, ok := learning.CorrectionOf("no, I meant open chrome")
	if !ok || corr != "open chrome" {
		t.Fatalf("correction %q %v", corr, ok)
	}
	s.Record("open chrom", "correction", "correction", corr)
	if s.LessonFor("Open  Chrom") != "open chrome" {
		t.Fatal("lesson must apply immediately")
	}
	if len(s.List()) != 2 {
		t.Fatalf("entries %v", s.List())
	}
	s.Clear()
	if len(s.List()) != 0 {
		t.Fatal("clear")
	}
}

func TestV75MultiStepStopBetweenSteps(t *testing.T) {
	eng := brain.New()
	eng.StopAll()
	defer eng.ResetStop()
	steps := []brain.PlanStep{
		{Action: "reply", Text: "one", Label: "one"},
		{Action: "reply", Text: "two", Label: "two"},
		{Action: "reply", Text: "three", Label: "three"},
	}
	resp := eng.ContinuePlan(steps, "en", brain.ProcessOptions{Language: "en"})
	for i, st := range resp.Steps {
		if st.Status != "cancelled" || st.Index != i+1 {
			t.Fatalf("step %d %+v", i, st)
		}
	}
	if !strings.Contains(resp.Reply, "Remaining steps were not done") {
		t.Fatalf("reply %q", resp.Reply)
	}
	_ = system.IsStopped
}

func TestV75MultiStepSequentialExact(t *testing.T) {
	eng := brain.New()
	steps := []brain.PlanStep{
		{Action: "reply", Text: "first", Label: "first"},
		{Action: "reply", Text: "second", Label: "second"},
	}
	resp := eng.ContinuePlan(steps, "en", brain.ProcessOptions{Language: "en"})
	if resp.Reply != "first second" || len(resp.Steps) != 2 {
		t.Fatalf("sequential exact: %q %+v", resp.Reply, resp.Steps)
	}
}

func TestV75ConnectDeadRelayFallsBack(t *testing.T) {
	old := relayFallbackAfter
	relayFallbackAfter = 10 * time.Millisecond
	defer func() { relayFallbackAfter = old }()
	a, h := testApp(t)
	cookie, csrf := login(t, a, h)
	_, _ = a.store.Update(func(c *config.Config) { c.RelayURL = "https://127.0.0.1:1" })
	post := func(path, body string) map[string]any {
		req := httptest.NewRequest("POST", "http://127.0.0.1:47891"+path, strings.NewReader(body))
		req.Host = "127.0.0.1:47891"
		req.Header.Set("Origin", "http://127.0.0.1:47891")
		req.Header.Set("X-Orbital-CSRF", csrf)
		req.AddCookie(&http.Cookie{Name: "orbital_session", Value: cookie})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}
	out := post("/api/connect/start", `{}`)
	if out["ok"] != true {
		t.Fatalf("start %v", out)
	}
	// v7.7: dead relay falls back to tunnel for this attempt but the
	// permanent relay URL is KEPT for the next Connect.
	// v7.25 permanent pairing: relay keeps retrying same room in
	// background; tunnel fallback joins and owns the visible stage.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if a.relaySkip.Load() {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !a.relaySkip.Load() {
		t.Fatal("dead relay must fall back to tunnel this attempt")
	}
	if a.relayURL() == "" {
		t.Fatal("v7.7: relay URL must be kept after fallback")
	}
	st := a.connectStatus()
	if st["stage"] == "Connecting to the relay..." {
		t.Fatalf("visible stage must be tunnel fallback, not infinite relay: %v", st)
	}
	if cp := post("/api/connect/copy", `{}`); st["state"] != "ready" && cp["ok"] == true {
		t.Fatalf("copy must refuse before Ready: %v", cp)
	}
	_ = post("/api/connect/disconnect", `{}`)
}
