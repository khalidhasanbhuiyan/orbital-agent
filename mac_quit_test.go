package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// Mac close must fully exit: shell terminate notifies backend via
// token-protected /internal/quit; wrong token is refused.
func TestInternalQuitRequiresInstanceToken(t *testing.T) {
	a := &app{instanceTok: "secret-token"}
	for _, tok := range []string{"", "wrong"} {
		req := httptest.NewRequest(http.MethodPost, "/internal/quit", nil)
		req.Header.Set("X-Orbital-Instance", tok)
		rec := httptest.NewRecorder()
		a.handleInternalQuit(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("token %q: got %d, want 403", tok, rec.Code)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/internal/quit", nil)
	req.Header.Set("X-Orbital-Instance", "secret-token")
	rec := httptest.NewRecorder()
	a.handleInternalQuit(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("GET: got %d, want 403", rec.Code)
	}
}

// Swift shell contract: quit paths terminate + notify backend,
// watchdog self-terminates if backend dies, hide stays hide-only.
func TestMacShellQuitContract(t *testing.T) {
	b, err := os.ReadFile("macos/OrbitalShell.swift")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		"applicationWillTerminate", "/internal/quit", "X-Orbital-Instance",
		"windowShouldClose", "startBackendWatchdog", "/healthz",
		`keyEquivalent: "q"`,
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("OrbitalShell.swift missing %q", want)
		}
	}
	d, err := os.ReadFile("window_darwin.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"killNativeShell", "Setpgid", "ORBITAL_INSTANCE_TOKEN"} {
		if !strings.Contains(string(d), want) {
			t.Fatalf("window_darwin.go missing %q", want)
		}
	}
}

// X/cross must fully quit on EVERY platform (v7.23 user rule):
// JS X posts /api/quit unconditionally, minimize hides to pill,
// backend hide endpoint still quits on darwin, menu-bar Hide stays
// a separate hide-only action.
func TestMacCrossFullyQuits(t *testing.T) {
	m, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	ms := string(m)
	i := strings.Index(ms, `"/api/ui/hide"`)
	if i < 0 {
		t.Fatal("hide endpoint missing")
	}
	seg := ms[i:]
	if j := strings.Index(seg, `"/api/ui/state"`); j > 0 {
		seg = seg[:j]
	}
	for _, want := range []string{`runtime.GOOS == "darwin"`, "a.quitApp()"} {
		if !strings.Contains(seg, want) {
			t.Fatalf("darwin X must quit, missing %q", want)
		}
	}
	if strings.Index(seg, "a.quitApp()") > strings.Index(seg, "HidePill") {
		t.Fatal("darwin quit must come before Windows HidePill path")
	}
	jb, err := os.ReadFile("internal/web/static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(jb)
	k := strings.Index(js, `$("btnMinimize").addEventListener`)
	if k < 0 {
		t.Fatal("btnMinimize handler missing")
	}
	h := js[k : k+500]
	// v7.23.3: Windows X asks Allow/Cancel first; Mac X quits
	// directly as before. Neither hides.
	if !strings.Contains(h, "showCloseConfirm") || !strings.Contains(h, `"/api/quit"`) {
		t.Fatal("X handler must confirm on Windows and quit on Mac")
	}
	if strings.Contains(h, "/api/ui/hide") {
		t.Fatal("X must not hide")
	}
	if !strings.Contains(js, "/api/ui/minimize") {
		t.Fatal("big minimize must be a real taskbar minimize on Windows")
	}
	sh, err := os.ReadFile("macos/OrbitalShell.swift")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sh), `"Hide Orbital"`) || !strings.Contains(string(sh), "hidePill") {
		t.Fatal("separate Hide must remain")
	}
}

// Interface must ALWAYS show in screenshots/screen share (user choice):
// Mac sharingType=.readWrite, Windows WDA_NONE, no capture exclusion.
// Own vision masking of pill rect stays (feedback avoidance only).
func TestAlwaysShowInCapture(t *testing.T) {
	sw, _ := os.ReadFile("macos/OrbitalShell.swift")
	if !strings.Contains(string(sw), "panel.sharingType = .readWrite") || strings.Contains(string(sw), "sharingType = .none") {
		t.Fatal("Mac panel must be sharingType=.readWrite")
	}
	win, _ := os.ReadFile("internal/ui/manager_windows.go")
	ws := string(win)
	if strings.Contains(ws, "0x00000011") || !strings.Contains(ws, "wdaNone") || !strings.Contains(ws, "includeInCapture") {
		t.Fatal("Windows must use WDA_NONE includeInCapture, never WDA_EXCLUDEFROMCAPTURE")
	}
	priv, _ := os.ReadFile("internal/system/privacy.go")
	if !strings.Contains(string(priv), "ownWindowRects()") {
		t.Fatal("own-vision pill masking must remain")
	}
}

// Force Quit Applications must list Orbital: regular activation
// policy + no LSUIElement, menu-bar icon and pill remain. Parent
// death (Force Quit SIGTERM/SIGKILL either process) leaves nothing:
// shell death -> backend quitApp; backend death -> shell watchdog
// kills snapshotted child groups then self-terminates.
func TestMacForceQuitVisibleAndParentDeathCleanup(t *testing.T) {
	sw, err := os.ReadFile("macos/OrbitalShell.swift")
	if err != nil {
		t.Fatal(err)
	}
	s := string(sw)
	for _, want := range []string{
		"NSApp.setActivationPolicy(.regular)",
		"NSStatusBar.system.statusItem", // menu-bar icon stays
		"applicationShouldHandleReopen", // Dock click shows pill
		"snapshotBackendChildren", "cleanupOwnedChildrenAfterBackendDeath", "backendDeathConfirmed",
		"ORBITAL_BACKEND_PID",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("OrbitalShell.swift missing %q", want)
		}
	}
	if strings.Contains(s, "setActivationPolicy(.accessory)") {
		t.Fatal("accessory policy hides Orbital from Force Quit/Dock")
	}
	pl, err := os.ReadFile("macos/Info.plist")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(pl), "LSUIElement") {
		t.Fatal("LSUIElement must be removed so Orbital shows in Force Quit/Dock")
	}
	d, err := os.ReadFile("window_darwin.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(d), "ORBITAL_BACKEND_PID=") {
		t.Fatal("backend must pass its pid to shell watchdog")
	}
	m, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	ms := string(m)
	// Shell killed (Force Quit) -> windowClosed -> quitApp full exit.
	if !strings.Contains(ms, "case windowClosed:") || !strings.Contains(ms, "a.quitApp()") {
		t.Fatal("shell death must quit whole system")
	}
	// Backend SIGTERM (Force Quit main app) -> stopAll + kill shell.
	if !strings.Contains(ms, "signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)") {
		t.Fatal("backend SIGTERM handler missing")
	}
}
