package main

import (
	"os"
	"strings"
	"testing"

	"orbital-agent/internal/config"
)

// v7.22.0: remaining Mac shell safety fixes from Safin static audit.
func TestMacShellSafety72111(t *testing.T) {
	if config.Version != "7.28.15" {
		t.Fatalf("version %q, want 7.28.12", config.Version)
	}
	b, err := os.ReadFile("macos/OrbitalShell.swift")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		// Cleanup: group signal only if whole group owned, else
		// individual identity-verified PIDs.
		"wholeGroupOwned", "currentMembers.allSatisfy",
		"for child in members { kill(child.pid, sig) }",
		"kill(-pgid, sig)",
		// Voice arming: native user action, not page script alone,
		// with an absolute session cap.
		"addLocalMonitorForEvents", "lastNativeUserActionAt",
		"hasRecentNativeUserAction(within: 15)",
		"voiceSessionCapUntil",
		"Page script alone can NEVER arm the mic",
		// Launch URL loopback only.
		"validatedLoopbackURLString", "about:blank",
		`host == "localhost"`, `host.hasPrefix("127.")`,
		// External navigation requires a real user gesture.
		"navigationAction.navigationType == .linkActivated",
		"hasRecentNativeUserAction(within: 5)",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("shell missing %q", want)
		}
	}
	// Negative-PGID kill only inside signalOwned (death-confirmed
	// cleanup path), and exactly the whole-group branch.
	if strings.Count(s, "kill(-") != 1 {
		t.Fatalf("kill(- occurrences = %d, want 1 (whole-group branch)",
			strings.Count(s, "kill(-"))
	}
	cleanup := s[strings.Index(s, "func cleanupOwnedChildrenAfterBackendDeath"):]
	cleanup = cleanup[:strings.Index(cleanup, "func startBackendWatchdog")]
	if !strings.Contains(cleanup, "kill(-pgid, sig)") ||
		!strings.Contains(cleanup, "backendDeathConfirmed()") {
		t.Fatal("group kill not inside death-confirmed cleanup")
	}
	// Voice arming must not be unconditional script arming anymore.
	if strings.Contains(s, "voiceSessionArmedUntil = Date().addingTimeInterval(60)") {
		t.Fatal("unconditional script voice arming still present")
	}
	// External open must be gesture-gated, not unconditional.
	if strings.Count(s, "NSWorkspace.shared.open(url)") != 1 {
		t.Fatal("external open count changed")
	}
	nav := s[strings.Index(s, "decidePolicyFor navigationAction"):]
	nav = nav[:strings.Index(nav, "requestMediaCapturePermissionFor")]
	if !strings.Contains(nav, ".linkActivated") {
		t.Fatal("external navigation not gesture-gated")
	}
	// Wake loop arms through the same authenticated path.
	js, _ := os.ReadFile("internal/web/static/app.js")
	if strings.Count(string(js), "voice-session-start") < 4 {
		t.Fatal("wake loop does not arm voice session")
	}
}
