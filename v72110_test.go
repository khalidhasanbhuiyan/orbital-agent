package main

import (
	"os"
	"strings"
	"testing"

	"orbital-agent/internal/config"
)

// v7.22.0: minimum macOS is honestly 14.0 everywhere —
// Info.plist, build script explicit universal targets, runtime
// helper+shell compile targets, README. No 12.x claim remains.
func TestMacMinimum14Honest(t *testing.T) {
	if config.Version != "7.28.15" {
		t.Fatalf("version %q, want 7.28.12", config.Version)
	}
	checks := map[string][]string{
		"macos/Info.plist": {
			"<key>LSMinimumSystemVersion</key><string>14.0</string>",
		},
		"macos/build-mac.sh": {
			`"$arch-apple-macos14.0"`,
			"lipo -create dist-mac/OrbitalShell-arm64 dist-mac/OrbitalShell-x86_64",
			"lipo -create dist-mac/OrbitalCapture-arm64 dist-mac/OrbitalCapture-x86_64",
			"codesign --verify --deep --strict",
		},
		"internal/system/capture_helper_darwin.go": {
			`arch+"-apple-macos14.0"`,
		},
		"window_darwin.go": {
			`arch+"-apple-macos14.0"`,
		},
		"MAC-README.md": {"macOS 14+"},
	}
	for f, wants := range checks {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		for _, w := range wants {
			if !strings.Contains(s, w) {
				t.Fatalf("%s missing %q", f, w)
			}
		}
		for _, bad := range []string{"macos12", "macOS 12+", "<string>12.0</string>"} {
			if strings.Contains(s, bad) {
				t.Fatalf("%s still claims %q", f, bad)
			}
		}
	}
}

// v7.22.0: no stable-TCC claim, no identifier-only DR weakening,
// diagnostics carry identifier/signature/CDHash/DR type.
func TestNoStableTCCClaimOrWeakenedDR(t *testing.T) {
	for _, f := range []string{
		"internal/system/capture_helper_darwin.go", "window_darwin.go",
		"macos/build-mac.sh", "MAC-README.md", "internal/system/permissions.go",
	} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		if strings.Contains(s, "--requirements") {
			t.Fatalf("%s still weakens designated requirement", f)
		}
		if !strings.Contains(s, "stable TCC identity") {
			t.Fatalf("%s missing honest TCC identity note", f)
		}
	}
	b, _ := os.ReadFile("main.go")
	for _, k := range []string{"codeIdentifier", "cdHash", "designatedRequirement", "helperCdHash", "reapprovalMayBeNeeded"} {
		if !strings.Contains(string(b), k) {
			t.Fatalf("connect diagnostics missing %s", k)
		}
	}
}

// Sentinel regression: health timeout must never kill a process
// group; cleanup only after exact backend death + identity recheck.
func TestWatchdogNeverKillsOnHealthFail(t *testing.T) {
	b, err := os.ReadFile("macos/OrbitalShell.swift")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		"backendDeathConfirmed", "errno == ESRCH",
		"cleanupOwnedChildrenAfterBackendDeath",
		"backendChildren = owned // replace: stale entries invalidated",
		"r.start == child.start", "health failure alone NEVER kills",
		"type == .microphone", "frame.isMainFrame",
		"voiceSessionArmedUntil", "decidePolicyFor navigationAction",
		"NSWorkspace.shared.open(url)",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("shell missing %q", want)
		}
	}
	for _, bad := range []string{"killBackendChildren", "fails >= 3", "backendChildGroups"} {
		if strings.Contains(s, bad) {
			t.Fatalf("shell still has unsafe %q", bad)
		}
	}
	// kill(-pgid) may appear only inside the death-confirmed cleanup.
	cleanup := s[strings.Index(s, "func cleanupOwnedChildrenAfterBackendDeath"):]
	cleanup = cleanup[:strings.Index(cleanup, "func startBackendWatchdog")]
	if strings.Count(s, "kill(-") != strings.Count(cleanup, "kill(-") {
		t.Fatal("negative-PGID kill outside death-confirmed cleanup")
	}
	js, _ := os.ReadFile("internal/web/static/app.js")
	if !strings.Contains(string(js), "voice-session-start") {
		t.Fatal("app.js does not arm explicit voice session")
	}
}
