package system

import (
	"os"
	"strings"
	"testing"
)

// v7.21.4: capture identity is the bundle identifier, helper source
// preflights before capture (no prompt loop), and permission state
// carries capture diagnostics.
func TestCaptureIdentityStable(t *testing.T) {
	if runtime := os.Getenv("GOOS"); runtime == "windows" {
		t.Skip()
	}
	src, err := os.ReadFile("orbital_capture.swift")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	if !strings.Contains(s, "CGPreflightScreenCaptureAccess()") ||
		!strings.Contains(s, "screen-permission-missing") {
		t.Fatal("helper must preflight and fail fast without prompting")
	}
	if strings.Count(s, "CGRequestScreenCaptureAccess") != 1 {
		t.Fatal("request API only in explicit request-screen mode")
	}
	st := EvaluatePermissions("darwin", true, false, true, true)
	st.CaptureIdentity = "io.github.khalidhasanbhuiyan.orbital-agent"
	if st.Features["live"] || !st.Features["chat"] {
		t.Fatalf("missing screen disables live only: %+v", st.Features)
	}
}
