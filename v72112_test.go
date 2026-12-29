package main

import (
	"os"
	"strings"
	"testing"

	"orbital-agent/internal/config"
)

// v7.22.0: packaged Mac layout comes from a GitHub Actions macOS
// runner, so the release zip itself contains the universal helper
// and shell instead of empty Helpers from a Linux build.
func TestMacPackagedWorkflow(t *testing.T) {
	if config.Version != "7.28.14" {
		t.Fatalf("version %q, want 7.28.12", config.Version)
	}
	b, err := os.ReadFile(".github/workflows/build-mac.yml")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		"runs-on: macos-14",
		"bash macos/build-mac.sh",
		"Contents/Helpers/OrbitalCapture",
		"Contents/MacOS/OrbitalShell",
		"lipo \"$bin\" -verify_arch arm64 x86_64",
		"codesign --verify --deep --strict",
		"actions/upload-artifact@v4",
		"gh release upload",
		"workflow_dispatch",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("build-mac.yml missing %q", want)
		}
	}
	// Ad-hoc only: never claim Developer ID / notarization in CI.
	if strings.Contains(s, "notarytool") || strings.Contains(s, "Developer ID Application") {
		t.Error("workflow must stay ad-hoc, no Developer ID/notarization claim")
	}
	sh, err := os.ReadFile("macos/build-mac.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sh), "shasum -a 256") {
		t.Error("build-mac.sh must work on macOS where sha256sum is absent")
	}
}
