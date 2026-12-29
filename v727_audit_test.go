package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"orbital-agent/internal/aiconnect"
	"orbital-agent/internal/brain"
	"orbital-agent/internal/config"
	"orbital-agent/internal/credstore"
	"orbital-agent/internal/muse"
	"orbital-agent/internal/relay"
	"orbital-agent/internal/system"
)

func auditPost(t *testing.T, h http.Handler, cookie, csrf, path, body string) map[string]any {
	t.Helper()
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

// Wait cancels in-flight work; paused Muse commands queue (delivery
// held) instead of dropping; Continue releases delivery.
func TestAuditWaitPausesInflightAndQueuesMuse(t *testing.T) {
	system.SetStopped(false)
	a, h := testApp(t)
	cookie, csrf := login(t, a, h)
	if err := a.selectBrain("muse"); err != nil {
		t.Fatal(err)
	}
	ctx, done := a.beginInflight(context.Background())
	defer done()
	out := auditPost(t, h, cookie, csrf, "/api/chat", `{"text":"wait"}`)
	if !a.isPaused() || !strings.Contains(out["reply"].(string), "Paused") {
		t.Fatalf("wait must pause: %v paused=%v", out, a.isPaused())
	}
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("wait must cancel in-flight context")
	}
	out = auditPost(t, h, cookie, csrf, "/api/chat", `{"text":"open notepad"}`)
	if out["pendingMuseId"] == "" || a.museQueueLen() != 1 {
		t.Fatalf("paused Muse command must queue, not drop: %v len=%d", out, a.museQueueLen())
	}
	if cmd := a.nextMuseCommand(); cmd != "" {
		t.Fatalf("delivery must be held while paused, got %q", cmd)
	}
	out = auditPost(t, h, cookie, csrf, "/api/chat", `{"text":"continue"}`)
	if a.isPaused() {
		t.Fatalf("continue must clear pause: %v", out)
	}
	if cmd := a.nextMuseCommand(); !strings.HasPrefix(cmd, "open notepad") {
		t.Fatalf("queued command must deliver after continue, got %q", cmd)
	}
}

// Continue revalidation bound: stale pause does not resume old task.
func TestAuditContinueRevalidationBound(t *testing.T) {
	system.SetStopped(false)
	a, _ := testApp(t)
	stats := system.SafeStats()
	a.recordJournal("open notepad", brain.Response{Steps: []brain.PlanStep{{Action: "open", Target: "notepad", Status: "done"}}}, "orbital")
	a.metaMu.Lock()
	a.pausedLatch = true
	a.pausedAt = time.Now().Add(-pauseRevalidateBound - time.Minute)
	a.pauseWindow = stats.ActiveWindow
	a.pauseScreenW, a.pauseScreenH = stats.ScreenWidth, stats.ScreenHeight
	a.metaMu.Unlock()
	resp, handled := a.handleMetaCommand(context.Background(), "continue", a.store.Get(), "orbital", false)
	if !handled || a.isPaused() || !strings.Contains(resp.Reply, "did not resume") {
		t.Fatalf("stale continue must Safe-Return without resuming: %+v", resp)
	}
	a.metaMu.Lock()
	journal := a.journalText
	a.metaMu.Unlock()
	if journal != "" {
		t.Fatal("stale continue must clear journal")
	}
	// Fresh pause with matching screen continues normally.
	a.metaMu.Lock()
	a.pausedLatch = true
	a.pausedAt = time.Now()
	a.pauseWindow = stats.ActiveWindow
	a.pauseScreenW, a.pauseScreenH = stats.ScreenWidth, stats.ScreenHeight
	a.metaMu.Unlock()
	resp, _ = a.handleMetaCommand(context.Background(), "continue", a.store.Get(), "orbital", false)
	if !strings.Contains(resp.Reply, "Continuing") {
		t.Fatalf("fresh continue: %+v", resp)
	}
}

// Stop clears the pause latch; stream path handles meta commands.
func TestAuditStopClearsLatchAndStreamMeta(t *testing.T) {
	system.SetStopped(false)
	a, h := testApp(t)
	cookie, csrf := login(t, a, h)
	req := httptest.NewRequest("POST", "http://127.0.0.1:47891/api/chat/stream", strings.NewReader(`{"text":"wait"}`))
	req.Host = "127.0.0.1:47891"
	req.Header.Set("Origin", "http://127.0.0.1:47891")
	req.Header.Set("X-Orbital-CSRF", csrf)
	req.AddCookie(&http.Cookie{Name: "orbital_session", Value: cookie})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !a.isPaused() || !strings.Contains(rec.Body.String(), "Paused") {
		t.Fatalf("stream wait must pause via meta, body=%s paused=%v", rec.Body.String(), a.isPaused())
	}
	a.stopAll()
	if a.isPaused() {
		t.Fatal("stop must clear pause latch")
	}
	a.resume()
	if system.IsStopped() {
		t.Fatal("resume must clear stop latch")
	}
}

// Replay/undo exclusivity + journal clearing on other-brain task.
func TestAuditReplayUndoBrainExclusivity(t *testing.T) {
	system.SetStopped(false)
	a, _ := testApp(t)
	a.recordJournal("type hello", brain.Response{Steps: []brain.PlanStep{{Action: "type", Text: "hello", Status: "done"}}}, "llm")
	resp, _ := a.handleMetaCommand(context.Background(), "replay", a.store.Get(), "orbital", false)
	if !strings.Contains(resp.Reply, "llm brain") {
		t.Fatalf("replay under wrong brain must refuse: %+v", resp)
	}
	resp, _ = a.handleMetaCommand(context.Background(), "undo", a.store.Get(), "orbital", false)
	if !strings.Contains(resp.Reply, "llm brain") {
		t.Fatalf("undo under wrong brain must refuse: %+v", resp)
	}
	// No-step task on another brain clears the stale journal.
	a.noteJournal("hello", brain.Response{Reply: "hi"}, "orbital")
	a.metaMu.Lock()
	j := a.journalText
	a.metaMu.Unlock()
	if j != "" {
		t.Fatal("other-brain task must clear stale journal")
	}
	// Same-brain journal is recorded for every path via noteJournal.
	a.noteJournal("open chrome", brain.Response{Steps: []brain.PlanStep{{Action: "open", Target: "chrome", Status: "done"}}}, "openrouter")
	a.metaMu.Lock()
	j, jb := a.journalText, a.journalBrain
	a.metaMu.Unlock()
	if j != "open chrome" || jb != "openrouter" {
		t.Fatalf("journal not pinned: %q %q", j, jb)
	}
}

// Brain switch cancels in-flight + CLI + approvals epoch; same-brain
// reselect cancels nothing.
func TestAuditBrainSwitchCancels(t *testing.T) {
	system.SetStopped(false)
	a, _ := testApp(t)
	if err := a.selectBrain("llm"); err != nil {
		t.Fatal(err)
	}
	ctx, done := a.beginInflight(context.Background())
	defer done()
	cliCtx, cliCancel := context.WithCancel(context.Background())
	a.cliMu.Lock()
	a.cliCancels = map[uint64]context.CancelFunc{1: cliCancel}
	a.cliMu.Unlock()
	_ = a.approvals.Create("test approval", 3, func() (string, error) { return "ran", nil })
	epoch := a.brainEpoch.Load()
	if err := a.selectBrain("llm"); err != nil { // same brain: no cancel
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
		t.Fatal("same-brain reselect must not cancel in-flight")
	default:
	}
	if err := a.selectBrain("orbital"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("brain switch must cancel in-flight context")
	}
	select {
	case <-cliCtx.Done():
	default:
		t.Fatal("brain switch must cancel CLI children")
	}
	if len(a.approvals.Pending()) != 0 {
		t.Fatal("brain switch must bump approvals epoch")
	}
	if a.brainEpoch.Load() <= epoch {
		t.Fatal("brain switch must bump brain epoch")
	}
}

// Approval continuation pinned to its brain.
func TestAuditApprovalPinnedBrain(t *testing.T) {
	system.SetStopped(false)
	a, _ := testApp(t)
	step := brain.PlanStep{Action: "type", Text: "hello", Label: "Type hello", Status: "needs_confirm"}
	resp := brain.Response{Reply: "confirm", Language: "en", PendingConfirm: &step,
		Steps: []brain.PlanStep{step}}
	a.attachApproval(&resp, "llm")
	if !resp.NeedsApproval || resp.ApprovalID == "" {
		t.Fatalf("approval not attached: %+v", resp)
	}
	// Selection is orbital, approval was planned by llm: must not run.
	oc := a.approvals.DecideOutcome(resp.ApprovalID, true)
	if !strings.Contains(oc.Message, "Brain changed") {
		t.Fatalf("pinned approval must refuse under other brain: %+v", oc)
	}
}

// Config patch epoch bump on controlMode/safetyLevel/safeMode.
func TestAuditConfigPatchEpochBump(t *testing.T) {
	system.SetStopped(false)
	a, h := testApp(t)
	cookie, csrf := login(t, a, h)
	for _, patch := range []string{
		`{"safetyLevel":"ask"}`, `{"safetyLevel":"smart"}`,
		`{"controlMode":"readonly"}`, `{"controlMode":"do"}`,
		`{"safeMode":false}`, `{"safeMode":true}`,
	} {
		_ = a.approvals.Create("pending", 3, func() (string, error) { return "ran", nil })
		if len(a.approvals.Pending()) == 0 {
			t.Fatal("setup approval missing")
		}
		auditPost(t, h, cookie, csrf, "/api/config", patch)
		if len(a.approvals.Pending()) != 0 {
			t.Fatalf("config patch %s must bump approvals epoch", patch)
		}
	}
}

// Direct control API ask/dual.
func TestAuditDirectControlAskDual(t *testing.T) {
	ask := config.Config{SafetyLevel: "ask", DualCheck: true, SafeMode: false}
	if directControlNeedsApproval(ask, "type", "hello", 1, "Type text") {
		t.Fatal("ordinary type must never ask, any mode (v7.28.3)")
	}
	if !directControlNeedsApproval(ask, "window", "close", 2, "Close window") {
		t.Fatal("safetyLevel=ask must approve tier2 direct control")
	}
	if directControlNeedsApproval(ask, "stats", "", 0, "Stats") {
		t.Fatal("read-only direct control must not ask")
	}
	dual := config.Config{SafetyLevel: "smart", DualCheck: true, SafeMode: false}
	if !directControlNeedsApproval(dual, "click", "Delete", 3, "Click Delete") {
		t.Fatal("risky click must ask")
	}
	if directControlNeedsApproval(dual, "click", "", 1, "Click on screen") {
		t.Fatal("ordinary click must not ask under dual-check")
	}
	off := config.Config{SafetyLevel: "smart", DualCheck: false, SafeMode: false}
	if directControlNeedsApproval(off, "type", "hello", 1, "Type text") {
		t.Fatal("smart+dual off ordinary type must not ask")
	}
}

// Stop -> Resume reconnects paired (same token), idempotently;
// relaySkip clears on recovery; disconnect always rotates.
func TestAuditStopResumeReconnectAndDisconnectRotate(t *testing.T) {
	system.SetStopped(false)
	t.Setenv("ORBITAL_RELAY_URL", "")
	srv := httptest.NewServer(relay.NewServer().Handler())
	defer srv.Close()
	a, h := testApp(t)
	cookie, csrf := login(t, a, h)
	a.creds = credstore.NewMemory()
	a.ai = aiconnect.New(a.store, a.creds)
	a.mcpSrv = &muse.Server{Store: a.store, Approvals: a.approvals, Token: a.museToken, OnCall: a.onMuseCall}
	_, _ = a.store.Update(func(c *config.Config) { c.RelayURL = srv.URL })
	tok := a.museToken()
	auditPost(t, h, cookie, csrf, "/api/connect/start", `{}`)
	waitRelay := func() {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if _, rs := a.bridgeStates(); rs == "ready" {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("relay never ready: %v", a.connectStatus())
	}
	waitRelay()
	a.relaySkip.Store(true)
	a.onBridgeState()
	if a.relaySkip.Load() {
		t.Fatal("relaySkip must clear on relay recovery")
	}
	a.stopAll()
	if !system.IsStopped() {
		t.Fatal("stop latch")
	}
	a.resume()
	waitRelay()
	if a.museToken() != tok {
		t.Fatal("Stop->Resume must reconnect paired with same token")
	}
	a.resume() // idempotent: no double connect, token unchanged
	waitRelay()
	if a.museToken() != tok {
		t.Fatal("double Resume must not rotate/reconnect anew")
	}
	// Disconnect rotates even when bridge is inactive afterwards.
	auditPost(t, h, cookie, csrf, "/api/connect/disconnect", `{}`)
	tok2 := a.museToken()
	if tok2 == tok {
		t.Fatal("disconnect must rotate token")
	}
	auditPost(t, h, cookie, csrf, "/api/connect/disconnect", `{}`)
	if a.museToken() == tok2 {
		t.Fatal("disconnect must rotate token unconditionally (inactive too)")
	}
	a.relayClient().Stop()
}

// Queue FIFO lease/order guard + corrupt backup.
func TestAuditQueueLeaseOrderAndCorruptBackup(t *testing.T) {
	system.SetStopped(false)
	a := &app{museQueuePath: filepath.Join(t.TempDir(), "q.json")}
	id1, _, _ := a.queueMuseCommand("first", false)
	_, _, _ = a.queueMuseCommand("second", false)
	if cmd := a.nextMuseCommand(); !strings.HasPrefix(cmd, "first") {
		t.Fatalf("head first: %q", cmd)
	}
	if cmd := a.nextMuseCommand(); cmd != "" {
		t.Fatalf("order guard: second must not deliver while head leased, got %q", cmd)
	}
	// Expire the lease: head redelivers with same id, still not second.
	a.museMu.Lock()
	a.museQueue[0].PickedAt = time.Now().Add(-museRedeliverAfter - time.Second).UnixNano()
	a.museMu.Unlock()
	if cmd := a.nextMuseCommand(); !strings.HasPrefix(cmd, "first") || !strings.Contains(cmd, id1) {
		t.Fatalf("lease expiry must redeliver head: %q", cmd)
	}
	a.pushMuseReply("done", false, id1)
	if cmd := a.nextMuseCommand(); !strings.HasPrefix(cmd, "second") {
		t.Fatalf("second after head answered: %q", cmd)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "q.json")
	if err := os.WriteFile(path, []byte("{corrupt!!"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := &app{museQueuePath: path}
	if b.museQueueLen() != 0 {
		t.Fatal("corrupt queue must start empty")
	}
	backups, _ := filepath.Glob(path + ".corrupt-*")
	if len(backups) != 1 {
		t.Fatalf("corrupt queue backup missing: %v", backups)
	}
	data, _ := os.ReadFile(backups[0])
	if string(data) != "{corrupt!!" {
		t.Fatalf("backup must preserve original bytes, got %q", data)
	}
	if _, _, ok := b.queueMuseCommand("after corrupt", false); !ok || b.museQueueLen() != 1 {
		t.Fatal("queue must work after corrupt backup")
	}
}

// Doctor truthful checks + BN details + DPI/regression; Privacy Lens.
func TestAuditDoctorAndPrivacyLens(t *testing.T) {
	system.SetStopped(false)
	a, _ := testApp(t)
	if err := a.selectBrain("llm"); err != nil {
		t.Fatal(err)
	}
	d := a.doctor()
	checks, _ := d["checks"].([]doctorCheck)
	byName := map[string]doctorCheck{}
	for _, c := range checks {
		byName[c.Name] = c
		if c.DetailBN == "" || c.NameBN == "" {
			t.Errorf("check %s missing BN detail/name: %+v", c.Name, c)
		}
	}
	if byName["Brain"].OK {
		t.Errorf("doctor brain must be truthful: llm without model not ok: %+v", byName["Brain"])
	}
	for _, name := range []string{"Display DPI/multi-monitor", "Regression invariants", "Share scope (Privacy Lens)", "Paused"} {
		if _, ok := byName[name]; !ok {
			t.Errorf("doctor missing %s check", name)
		}
	}
	if !byName["Regression invariants"].OK {
		t.Errorf("regression invariants should hold: %+v", byName["Regression invariants"])
	}
	preview := a.sharePreviewState()
	if preview["captureTaken"] != false || preview["descriptionBn"] == "" {
		t.Fatalf("privacy lens preview state: %v", preview)
	}
	_, _ = a.store.Update(func(c *config.Config) { c.ShareScope = "window"; c.ShareWindow = "" })
	if a.doctor()["ok"] == true {
		// window scope with no window fails closed; other checks may
		// also fail, but overall must not claim ok.
		t.Fatal("doctor must not claim ok with window scope and no window")
	}
}

// Guide overlay: single language, all steps, label fallback.
func TestAuditGuideOverlay(t *testing.T) {
	resp := brain.Response{Language: "bn", Steps: []brain.PlanStep{
		{Action: "click_at", Target: "0.5,0.5", Label: "Click Send", LabelBN: "পাঠান ক্লিক করুন", Status: "guide"},
		{Action: "type", Text: "hi", Status: "guide"},
	}}
	cmd, ok := guideOverlayCmd(resp, config.Config{Language: "en"}, 1920, 1080)
	if !ok || strings.Contains(cmd.Text, "Guide:") || !strings.Contains(cmd.Text, "গাইড:") {
		t.Fatalf("BN guide must be single-language BN, no EN flash: %+v", cmd)
	}
	if !strings.Contains(cmd.Text, "1.") || !strings.Contains(cmd.Text, "2.") {
		t.Fatalf("guide note must list all steps: %q", cmd.Text)
	}
	multi := brain.Response{Language: "en", Steps: []brain.PlanStep{
		{Action: "click_at", Target: "0.25,0.5", Status: "guide"},
		{Action: "click_at", Target: "0.75,0.5", Label: "OK", Status: "guide"},
	}}
	cmd, ok = guideOverlayCmd(multi, config.Config{}, 1920, 1080)
	if !ok || len(cmd.Items) != 2 || cmd.Items[0].Label == "" {
		t.Fatalf("multi guide steps must be numbered with labels: %+v", cmd)
	}
}

// CLI env strip + redaction + process kill.
func TestAuditCLIEnvRedactKill(t *testing.T) {
	env := cliEnv([]string{
		"PATH=/bin", "HOME=/home/u", "CODEX_HOME=/home/u/.codex",
		"OPENAI_API_KEY=sk-secret", "AWS_SECRET_ACCESS_KEY=x", "GITHUB_TOKEN=x",
		"ANTHROPIC_AUTH_TOKEN=x", "MY_PASSWORD=x", "SSH_AUTH_SOCK=/tmp/s",
		"HTTPS_PROXY=https://user:pass@proxy.example", "HTTP_PROXY=http://proxy.example:8080",
	})
	joined := strings.Join(env, "\n")
	for _, bad := range []string{"OPENAI_API_KEY", "AWS_SECRET", "GITHUB_TOKEN", "ANTHROPIC", "MY_PASSWORD", "SSH_AUTH", "user:pass"} {
		if strings.Contains(joined, bad) {
			t.Errorf("cli env leaked %s: %v", bad, env)
		}
	}
	for _, good := range []string{"PATH=/bin", "HOME=/home/u", "CODEX_HOME=", "HTTP_PROXY=http://proxy.example:8080"} {
		if !strings.Contains(joined, good) {
			t.Errorf("cli env missing %s: %v", good, env)
		}
	}
	red := redactCLIText("Authorization: Bearer abcdefgh12345678 key sk-abcdefgh12345678\n$ rm -rf /tmp/x")
	if strings.Contains(red, "abcdefgh12345678") || strings.Contains(red, "rm -rf") {
		t.Fatalf("redaction failed: %q", red)
	}
	if runtime.GOOS == "windows" {
		return
	}
	dir := t.TempDir()
	script := "#!/bin/sh\nsleep 30\n"
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	a := &app{}
	done := make(chan error, 1)
	go func() {
		_, err := a.runCLIBrain(context.Background(), "codex-cli", "hi")
		done <- err
	}()
	time.Sleep(300 * time.Millisecond)
	a.cancelCLIBrains()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("killed CLI must error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("CLI process was not killed on cancel")
	}
}

// Proofline evidence + lastCommand/learning race seams.
func TestAuditProoflineAndRaceSeams(t *testing.T) {
	resp := brain.Response{Reply: "Done.", Language: "en", Engine: "ai-connect", Provider: "openrouter",
		Steps: []brain.PlanStep{{Status: "done"}, {Status: "failed"}}}
	appendProofline(&resp)
	if !strings.Contains(resp.Reply, "Proof: 1/2 steps done") || !strings.Contains(resp.Reply, "1 failed") {
		t.Fatalf("proofline missing: %q", resp.Reply)
	}
	before := resp.Reply
	appendProofline(&resp)
	if resp.Reply != before {
		t.Fatal("proofline must be idempotent")
	}

	system.SetStopped(false)
	a, _ := testApp(t)
	_, _ = a.store.Update(func(c *config.Config) {
		c.LearningShareConsent = true
		c.LearningAgreementDone = true
	})
	a.purgeLearningShare()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				a.setLastCommand("open chrome")
				_ = a.getLastCommand()
				a.enqueueLearningShare("open chrome", "open", "done", "")
				_ = a.shareStore().List()
			}
		}(i)
	}
	wg.Wait()
	a.purgeLearningShare()
	if len(a.shareStore().List()) != 0 {
		t.Fatal("purge after concurrent enqueue must empty queue")
	}
	// Per-app share store isolation.
	b, _ := testApp(t)
	if a.shareStore() == b.shareStore() {
		t.Fatal("share store must be per-app, not process-global")
	}
}

// Relay URL hardening.
func TestAuditRelayURL(t *testing.T) {
	for u, want := range map[string]bool{
		"https://relay.example":           true,
		"wss://relay.example:8443":        true,
		"http://127.0.0.1:8080":           true,
		"http://localhost":                true,
		"http://127.0.0.1.evil.example":   false,
		"https://user:pass@relay.example": false,
		"https://relay.example?token=x":   false,
		"https://relay.example#frag":      false,
		"https://relay.example:99999":     false,
		"https://relay.example:0":         false,
		"ftp://relay.example":             false,
		"https://relay example":           false,
		"":                                false,
	} {
		if got := validRelayURL(u); got != want {
			t.Errorf("validRelayURL(%q)=%v want %v", u, got, want)
		}
	}
}
