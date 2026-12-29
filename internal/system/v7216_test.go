package system

import (
	"os"
	"strings"
	"testing"
)

// v7.21.6: macOS 26 removed CGDisplayCreateImage from the SDK, so
// the helper must capture via ScreenCaptureKit, preflight via
// CGPreflight + SCShareableContent verify, and compile failure
// must be a distinct code from permission missing.
func TestMacCaptureScreenCaptureKit(t *testing.T) {
	src, err := os.ReadFile("orbital_capture.swift")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	if strings.Contains(s, "CGDisplayCreateImage(") {
		t.Fatal("CGDisplayCreateImage unavailable on macOS 26 SDK; must not be called")
	}
	for _, want := range []string{
		"import ScreenCaptureKit",
		"SCScreenshotManager.captureImage",
		"SCShareableContent.current",
		"CGPreflightScreenCaptureAccess()",
		"screen-permission-missing",
		"capture-failed",
		"encode-failed",
		"orbital-capture-3",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("helper missing %q", want)
		}
	}
	if strings.Count(s, "CGRequestScreenCaptureAccess") != 1 {
		t.Fatal("request API only in explicit request-screen mode")
	}
	// Capture must gate on preflight before SCK capture.
	ci := strings.Index(s, "SCScreenshotManager.captureImage")
	pi := strings.LastIndex(s[:ci], "CGPreflightScreenCaptureAccess()")
	if pi < 0 {
		t.Fatal("capture must preflight before ScreenCaptureKit capture")
	}
}

func TestCaptureErrorCodesDistinct(t *testing.T) {
	cases := map[int]string{
		3: ErrScreenPermission,
		4: ErrCaptureFailed,
		5: ErrEncodeFailed,
		6: ErrPreflightFailed,
		7: ErrCaptureUnsupported,
		2: ErrHelperTransport,
		1: ErrHelperTransport,
	}
	for exit, want := range cases {
		if got := helperExitCode(exit); got != want {
			t.Fatalf("exit %d: got %s want %s", exit, got, want)
		}
	}
	compile := captureErr(ErrHelperCompile, "swiftc exit 1")
	if CaptureErrorCode(compile) == ErrScreenPermission {
		t.Fatal("compile failure must not be permission missing")
	}
	if !strings.Contains(compile.Error(), "[helper_compile_failed]") {
		t.Fatalf("error must carry code: %v", compile)
	}
}
