package main

import (
	"os"
	"strings"
	"testing"
)

// v4.1 regression guards: native-window change must not break re-show,
// update self-install, or pill-only startup (photo: dark square below).
func TestV41RegressionGuards(t *testing.T) {
	checks := map[string][]string{
		"main.go": {"windowAlreadyOpen", "must NOT stopAll", "post-update",
			"updateSiblingOld", "/api/update/status", "updater.Progress()"},
		"window_windows.go": {"ui.BigLogicalW", "ui.BigLogicalH", "windowClosed"},
		"internal/updater/updater.go": {"update.json", "fetchManifest",
			"setProgressBytes(\"downloading\"", "post-update", "rolled back",
			`"OrbitalAgent.exe", "OrbitalAgent-v5.8.exe", "OrbitalAgent-v5.7.exe", "OrbitalAgent-v5.6.exe", "OrbitalAgent-v5.5.exe", "OrbitalAgent-v5.4.exe", "OrbitalAgent-v5.3.exe", "OrbitalAgent-v5.2.exe", "OrbitalAgent-v5.1.exe", "OrbitalAgent-v5.0.exe", "OrbitalAgent-v4.9.exe", "OrbitalAgent-v4.8.exe", "OrbitalAgent-v4.7.exe", "OrbitalAgent-v4.6.exe", "OrbitalAgent-v4.5.exe", "OrbitalAgent-v4.4.exe", "OrbitalAgent-v4.3.exe"`, "size mismatch"},
		"internal/ui/manager_windows.go": {"roundWindowCorners",
			"DwmSetWindowAttribute", "CreateRoundRectRgn", "AdoptNativeWindow"},
		"internal/web/static/app.js": {`setMode("pill")`, "pollUpdateProgress",
			"/api/update/status"},
	}
	for file, needles := range checks {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		for _, n := range needles {
			if !strings.Contains(string(b), n) {
				t.Errorf("%s missing %q", file, n)
			}
		}
	}
	// launchWindow already-open branch must not contain stopAll.
	b, _ := os.ReadFile("main.go")
	s := string(b)
	i := strings.Index(s, "case windowAlreadyOpen:")
	j := strings.Index(s, "case windowClosed:")
	if i < 0 || j < 0 || strings.Contains(s[i:j], "stopAll()") {
		t.Error("windowAlreadyOpen branch must not stopAll")
	}
}
