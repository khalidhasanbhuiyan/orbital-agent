package main

import (
	"os"
	"strings"
	"testing"
)

// v3.4 startup regression guards (source-level, Windows behaviour untested):
// dedicated browser profile, heartbeat ladder, visible dialog, log file,
// visible expanded start (not tiny orb/strip, v3.6).
func TestStartupV34Guards(t *testing.T) {
	mainSrc, _ := os.ReadFile("main.go")
	for _, want := range []string{"startup.log", "ShowErrorDialog", "uiSeen", "আগেই চলছে"} {
		if !strings.Contains(string(mainSrc), want) {
			t.Errorf("main.go missing %q", want)
		}
	}
	launch, _ := os.ReadFile("internal/system/launcher_windows.go")
	for _, want := range []string{"--user-data-dir=", "exited immediately", "340,440"} {
		if !strings.Contains(string(launch), want) {
			t.Errorf("launcher missing %q", want)
		}
	}
	mgr, _ := os.ReadFile("internal/ui/manager_windows.go")
	if !strings.Contains(string(mgr), "NewPillMachine(PillBig)") {
		t.Error("pill must start in StartupState, not tiny Orb/strip")
	}
}
