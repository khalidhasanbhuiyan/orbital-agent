package system

import (
	"os"
	"strings"
	"testing"
)

// v7.21.7: SCContentFilter.pointPixelScale is Float while
// contentRect.width/height are CGFloat. Multiplying them directly
// failed swiftc -typecheck on Swift 6.3.2 (macOS 26.5.1), so the
// helper never compiled. The scale must be converted to CGFloat
// before the multiplication, in the embedded source (which is also
// the release OrbitalCapture.swift copied into the bundle).
func TestCaptureScaleCGFloatConversion(t *testing.T) {
	src, err := os.ReadFile("orbital_capture.swift")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	if !strings.Contains(s, "let scale = CGFloat(max(filter.pointPixelScale, 1))") {
		t.Fatal("scale must convert Float pointPixelScale to CGFloat")
	}
	if strings.Contains(s, "let scale = max(filter.pointPixelScale, 1)") {
		t.Fatal("bare Float scale breaks CGFloat multiplication (Swift 6.3)")
	}
	if !strings.Contains(s, "orbital-capture-3") {
		t.Fatal("helper version must bump so stale helpers recompile")
	}
}
