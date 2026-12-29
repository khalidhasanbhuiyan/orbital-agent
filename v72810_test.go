package main

import (
	"os"
	"strings"
	"testing"

	"orbital-agent/internal/config"
	"orbital-agent/internal/security"
)

// v7.28.12 noted list: toggles, Safe OFF no permission, fullscreen,
// talk popup fit, Live RAM, pause keeps connection, one Update.
func TestV72810Notes(t *testing.T) {
	if config.Version != "7.28.13" {
		t.Fatalf("version %q", config.Version)
	}
	htmlB, _ := os.ReadFile("internal/web/static/index.html")
	jsB, _ := os.ReadFile("internal/web/static/app.js")
	cssB, _ := os.ReadFile("internal/web/static/style.css")
	mainB, _ := os.ReadFile("main.go")
	winB, _ := os.ReadFile("internal/ui/manager_windows.go")
	h, j, css, mn, win := string(htmlB), string(jsB), string(cssB), string(mainB), string(winB)
	// 1+8 toggles + single Update button, both updates in panel.
	for _, want := range []string{`togglePanel("settingsBox")`, `togglePanel("updatesPanelBox")`, `togglePanel("brainPanelBox")`} {
		if !strings.Contains(j, want) {
			t.Errorf("app.js missing %s", want)
		}
	}
	if strings.Contains(h, `id="navBrainUpdate"`) || !strings.Contains(h, `id="btnSettingsUpdate"`) || !strings.Contains(h, `id="btnThemeMode"`) || !strings.Contains(h, `id="btnUpdateIcon"`) {
		t.Error("sidebar must have one Update button")
	}
	if !strings.Contains(h, `id="updatesBox"`) || !strings.Contains(h, `id="brainUpdateBox"`) {
		t.Error("Update panel must show Orbital + Brain")
	}
	// 2 Safe OFF: explorer /select + dir no card; floor still asks.
	if security.NeedsApprovalFor("shell", `explorer.exe /select,"$env:USERPROFILE\Downloads\plan.pdf"`, 3, false, false) {
		t.Error("Safe OFF explorer /select must not ask")
	}
	if security.NeedsApprovalFor("shell", "dir", 3, false, false) {
		t.Error("Safe OFF dir must not ask")
	}
	if !security.NeedsApprovalFor("shell", "dir", 3, false, true) {
		t.Error("Safe ON shell must ask")
	}
	if !security.NeedsApprovalFor("click", "Pay now", 3, false, false) {
		t.Error("payment floor must ask even Safe OFF")
	}
	if !security.NeedsApprovalFor("shell", "del file.txt", 3, false, false) {
		t.Error("destructive must ask even Safe OFF")
	}
	if strings.Contains(css, "background: rgba(229, 72, 77, 0.12)") {
		t.Error("approval card must not be big red")
	}
	// 3 fullscreen: minmax ceiling + verified maximize.
	for _, want := range []string{"mm.MaxTrack.X", "workAreaRectFor", "maximize not verified"} {
		if !strings.Contains(win, want) {
			t.Errorf("manager_windows.go missing %s", want)
		}
	}
	// 4 talk popup fit phases.
	if !strings.Contains(css, `data-phase="speaking"] #btnLiveVoicePill`) {
		t.Error("talk pill speaking fit missing")
	}
	// 5 Live RAM caps.
	for _, want := range []string{"LIVE_PREROLL_MS = 800", "createScriptProcessor(2048", "first ? 1000 : 2800"} {
		if !strings.Contains(j, want) {
			t.Errorf("live RAM cap missing %s", want)
		}
	}
	// 7 pause keeps connection.
	if strings.Contains(mn, "a.relayClient().Stop()\n\tif a.store != nil {\n\t\t_, _ = a.store.Update(func(c *config.Config) { c.MuseEnabled = false })") {
		t.Error("stopAll must not disconnect relay")
	}
	if !strings.Contains(mn, "Paused — still connected") {
		t.Error("paused-connected status missing")
	}
	if strings.Contains(j, `state.connectState = "stopped"; state.connectCopied = false;
    state.connectHint = false; state.museConnected = false;
    connectRenderSig = ""; renderConnectState();
    cancelRecording();`) {
		t.Error("onStop must not clear Muse connection")
	}
}
