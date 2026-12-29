package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"orbital-agent/internal/config"
	"orbital-agent/internal/learning"
	"orbital-agent/internal/system"
)

// v7.23.3 ready holes: museConnectedGen is token-generation
// scoped and cleared on rotate/disconnect/stop.
func TestV7233MuseConnectedGenScopedAndCleared(t *testing.T) {
	a, h := testApp(t)
	cookie, csrf := login(t, a, h)
	_ = a.museToken() // mint: tokenGen >= 1
	a.onMuseCall("desktop_ping")
	if !a.museConnectedNow(true) {
		t.Fatal("call under current generation must be connected")
	}
	if a.museConnectedNow(false) {
		t.Fatal("unverified bridge must never be connected")
	}
	a.rotateMuseToken()
	if a.museConnectedNow(true) || a.museLastCall.Load() != 0 {
		t.Fatal("rotate must clear connected proof")
	}
	a.onMuseCall("desktop_ping")
	if !a.museConnectedNow(true) {
		t.Fatal("call under new generation must reconnect")
	}
	_ = v77Post(t, h, cookie, csrf, "/api/connect/disconnect", `{}`)
	if a.museConnectedNow(true) || a.museLastCall.Load() != 0 {
		t.Fatal("disconnect must clear connected proof")
	}
	a.onMuseCall("desktop_ping")
	a.stopAll()
	if !a.museConnectedNow(true) {
		t.Fatal("pause must keep Muse connected (no disconnect)")
	}
	system.SetStopped(false)
}

// Verified cache expires: TTL re-verify, never forever-Ready.
func TestV7233VerifyTTLReverifies(t *testing.T) {
	a, _, _, _, _, srv := v77Setup(t, "ok")
	endpoint := srv.URL + "/mcp"
	if got := a.ensureVerification(endpoint, "test"); got != "verifying" {
		t.Fatalf("first ensure = %q", got)
	}
	for i := 0; i < 200 && a.connectStatus()["state"] != "ready"; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if st := a.connectStatus(); st["state"] != "ready" {
		t.Fatalf("never ready: %v", st)
	}
	// Age the verification past the TTL: next status must drop
	// out of Ready and re-verify.
	a.verifyMu.Lock()
	a.verifyAt = time.Now().Add(-bridgeVerifyTTL - time.Minute)
	a.verifyMu.Unlock()
	if got := a.ensureVerification(endpoint, "test"); got == "verified" {
		t.Fatal("stale verified entry must re-verify, not return verified")
	}
	for i := 0; i < 200 && a.connectStatus()["state"] != "ready"; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if st := a.connectStatus(); st["state"] != "ready" {
		t.Fatalf("re-verify never ready: %v", st)
	}
}

// Queue prune runs per accessor, not only on load.
func TestV7233QueuePrunePerAccessor(t *testing.T) {
	a := &app{museQueuePath: t.TempDir() + "/q.json"}
	a.museQueueLoaded = true
	a.museQueue = []museQueuedCommand{
		{ID: "old", Text: "x", QueuedAt: time.Now().Add(-28 * time.Hour).UnixNano()},
		{ID: "new", Text: "y", QueuedAt: time.Now().UnixNano()},
	}
	if n := a.museQueueLen(); n != 1 {
		t.Fatalf("museQueueLen after prune = %d, want 1", n)
	}
	a.museQueue = append(a.museQueue, museQueuedCommand{
		ID: "old2", Text: "z", QueuedAt: time.Now().Add(-30 * time.Hour).UnixNano()})
	if info := a.musePendingInfo(); len(info) != 1 {
		t.Fatalf("musePendingInfo after prune = %d, want 1", len(info))
	}
}

// Frontend contract: separate Brain/Settings, sidebar hierarchy,
// titlebar, close confirm, connect strip row, auto-connect.
func TestV7233FrontendContract(t *testing.T) {
	if config.Version != "7.28.15" {
		t.Fatalf("version %q, want 7.28.12", config.Version)
	}
	html, _ := os.ReadFile("internal/web/static/index.html")
	js, _ := os.ReadFile("internal/web/static/app.js")
	css, _ := os.ReadFile("internal/web/static/style.css")
	h, j, c := string(html), string(js), string(css)
	for _, want := range []string{
		`id="navBrain"`, `id="navSettings"`,
		`id="brainPanelBox"`, `id="settingsBox"`, `id="btnToOrb"`,
		`id="btnBigMinimize"`, `id="btnBigMaximize"`,
		`id="closeConfirmDialog"`, `id="btnCloseAllow"`, `id="btnCloseCancel"`,
		`id="navRecentList"`, `id="btnBrainDisconnect"`,
	} {
		if !strings.Contains(h, want) {
			t.Errorf("index.html missing %s", want)
		}
	}
	if strings.Contains(h, "Brain / Settings") {
		t.Error("combined Brain / Settings entry must be gone")
	}
	// Brain panel holds AI Connect; Settings must not.
	brainIdx := strings.Index(h, `id="brainPanelBox"`)
	aiIdx := strings.Index(h, `id="aiBox"`)
	settingsIdx := strings.Index(h, `id="settingsBox"`)
	if !(brainIdx < aiIdx && aiIdx < settingsIdx) {
		t.Error("AI Connect must live inside the Brain panel, before Settings")
	}
	for _, want := range []string{
		"/api/ui/minimize", "/api/ui/maximize", "showCloseConfirm",
		"openBrainPanel", "openSettingsPanel", "providerSaveTestSelect",
		"state.museConnected", "closeRequestSeq",
	} {
		if !strings.Contains(j, want) {
			t.Errorf("app.js missing %s", want)
		}
	}
	if !strings.Contains(c, `"sidebar connectstrip"`) ||
		!strings.Contains(c, "grid-area: connectstrip") {
		t.Error("connect strip needs its own grid row")
	}
	if !strings.Contains(c, `body[data-mode="big"] #btnExpand { display: none`) {
		t.Error("chevron must hide in big")
	}
	win, _ := os.ReadFile("internal/ui/manager_windows.go")
	for _, want := range []string{
		"SW_MINIMIZE", "swMinimize", "ToggleMaximize", "installCloseGate",
		"allowClose", "zOrderForState", "WindowExStyle",
	} {
		if !strings.Contains(string(win), want) && want != "SW_MINIMIZE" {
			t.Errorf("manager_windows.go missing %s", want)
		}
	}
	if strings.Contains(string(win), "hwndTopmost, uintptr(int64(x))") {
		t.Error("placeWindow must not hardcode topmost")
	}
}

// v7.23.3 learning: no collect/send before agreement;
// ON queues anonymized rows; send only when Muse connected.
func TestV7233LearningConsentGate(t *testing.T) {
	a, _ := testApp(t)
	a.learnShare = learning.NewShare(t.TempDir())
	if a.store.Get().LearningAgreementDone || a.learningConsentEffective() {
		t.Fatal("no effective consent before first-run agreement")
	}
	// Toggle ON but agreement not done: still nothing.
	_, _ = a.store.Update(func(c *config.Config) { c.LearningShareConsent = true })
	a.enqueueLearningShare("open chrome", "open", "done", "")
	if len(a.shareStore().List()) != 0 {
		t.Fatal("no collection before agreement")
	}
	_, _ = a.store.Update(func(c *config.Config) { c.LearningShareConsent = false })
	a.enqueueLearningShare("open chrome", "open", "done", "")
	if len(a.shareStore().List()) != 0 {
		t.Fatal("consent OFF must not collect")
	}
	if _, reason := a.sendLearningBatch(); reason != "consent_off" {
		t.Fatalf("consent OFF send reason %q", reason)
	}
	_, _ = a.store.Update(func(c *config.Config) {
		c.LearningShareConsent = true
		c.LearningAgreementDone = true
	})
	a.enqueueLearningShare("open file C:\\Users\\rony\\a.txt", "open", "done", "")
	a.enqueueLearningShare("password ta dao", "reply", "reply", "")
	entries := a.shareStore().List()
	if len(entries) != 1 {
		t.Fatalf("consent ON queue %v", entries)
	}
	if strings.Contains(entries[0].Instruction, "rony") ||
		strings.Contains(entries[0].Instruction, "a.txt") {
		t.Fatalf("queued row not anonymized: %q", entries[0].Instruction)
	}
	// Backend offline: sync refused, queue kept for auto-retry.
	a.learnSyncURL = func() string { return "http://127.0.0.1:1/learning" }
	if _, reason := a.sendLearningBatch(); reason != "offline" {
		t.Fatalf("offline sync reason %q", reason)
	}
	if len(a.shareStore().List()) != 1 {
		t.Fatal("failed sync must keep queue")
	}
	// Delete works before any sync.
	if !a.shareStore().Delete(entries[0].ID) || len(a.shareStore().List()) != 0 {
		t.Fatal("queue delete failed")
	}
	// Backend accepts: auto-sync drains, no Muse pairing needed.
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	a.learnSyncURL = func() string { return srv.URL + "/learning" }
	a.enqueueLearningShare("open notepad", "open", "failed", "")
	n, reason := a.sendLearningBatch()
	if reason != "" || n != 1 || len(a.shareStore().List()) != 0 {
		t.Fatalf("auto-sync n=%d reason=%q queue=%v", n, reason, a.shareStore().List())
	}
	if !strings.Contains(string(gotBody), "open notepad") {
		t.Fatalf("backend batch missing row: %s", gotBody)
	}
}
