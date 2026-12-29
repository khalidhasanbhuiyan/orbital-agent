package main

import (
	"os"
	"strings"
	"testing"
)

// v3.6 photo-evidence guards (source-level; real Edge/Win32 behaviour is
// untested off the user's laptop):
//  1. tiny strip + titlebar  -> expanded startup, PID/class/visible window
//     match, verified restyle + enforcement loop, maximize stripped,
//     DPI PerMonitorV2 manifest, profile-dir verification.
//  2. maximized white page  -> dark bg on html/body/shell (inline too),
//     panel max-width anchored top-center, size clamp band.
//  3. Listening, heard none -> RMS meter, adaptive threshold, Bangla
//     diagnosis, Settings mic test.
func TestV36PhotoEvidenceGuards(t *testing.T) {
	checks := map[string][]string{
		"internal/ui/layout.go": {
			"StartupState = PillBar", "ExpandedLogicalW = 340",
			"ExpandedLogicalH = 440", "ClampPhysicalSize",
			"SelectWindowCandidate", "StyleMaximizeBox",
		},
		"internal/ui/manager_windows.go": {
			"NewPillMachine(PillBig)", "GetWindowThreadProcessId",
			"GetClassNameW", "GetDpiForWindow", "swpFrameChanged",
			"startRestyleLoop", "enforceWindow",
			"runtime.LockOSThread()", "procRegisterHotKey",
		},
		"internal/system/launcher_windows.go": {
			"verifyProfileDir", "profileInUse", "--user-data-dir=",
			"browser profile dir verified",
		},
		"internal/system/system_windows.go": {
			"SetProcessDpiAwarenessContext", "PerMonitorV2",
		},
		"orbital.manifest": {"PerMonitorV2", "dpiAwareness"},
		"main.go":          {},
		"internal/web/static/index.html": {
			`data-mode="big"`, "#212121!important", "micMeter",
			"btnMicTest", "dragHandle",
		},
		"internal/web/static/style.css": {
			"html, body { background: #212121", "max-width: 340px",
			".mic-meter", ".drag-handle",
			// compact accordion: internal scroll, panel bounded
			"#aiProviderList", "one scroll area",
			"max-height: calc(100dvh - 72px)", ".provider-head",
			".settings-body", "no nested scroll",
		},
		"internal/web/static/app.js": {
			`mode: "expanded"`, "speechThreshold", "setMicMeter",
			"micDiagKey", "runMicTest", "devicePixelRatio",
			"#dragHandle, #pillMain, #orbButton",
			// live interim transcript + pause toggle, no auto-restart
			"mergeTranscript", "sendPartial", "PARTIAL_STEP_MS",
			"partial: true", "pauseVoice", "voicePaused",
			"heard_prefix", "NO auto-restart", // v6.9: provider-desc/accordion removed (minimal UI)
			"provider-config",
		},
		"internal/voice/transcript.go": {
			"MergeTranscript", "TranscriptPaused", "func (m *TranscriptMachine) Pause",
		},
		"internal/whisper/whisper.go": {"TranscribePartial", "ErrTranscribeBusy"},
		"internal/web/static/i18n.js": {
			"mic_no_signal", "mic_too_quiet", "mic_test_btn",
			"কোনো শব্দ আসছে না",
		},
		"internal/voice/level.go": {
			"MinSpeechRMS", "Diagnose", "MicTestResult",
		},
	}
	for f, subs := range checks {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Errorf("read %s: %v", f, err)
			continue
		}
		for _, s := range subs {
			if !strings.Contains(string(b), s) {
				t.Errorf("%s missing %q", f, s)
			}
		}
	}
	// The page must never paint white: no white page background anywhere
	// in the shell CSS (button foregrounds etc. are fine, backgrounds not).
	css, _ := os.ReadFile("internal/web/static/style.css")
	for _, bad := range []string{
		"html, body { background: #fff", "body { background: white",
		"background: #ffffff",
	} {
		if strings.Contains(string(css), bad) {
			t.Errorf("style.css contains white page background %q", bad)
		}
	}
}
