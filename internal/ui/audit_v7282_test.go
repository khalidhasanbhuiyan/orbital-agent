package ui

import "testing"

// Audit v7.28.2: window position clamping must respect the virtual
// screen (second monitor left of/above the primary has a negative
// origin), not just the primary screen's 0..W range.
func TestClampToVirtualSecondMonitor(t *testing.T) {
	// Two 1920x1080 monitors, second on the left: virtual origin
	// (-1920, 0), size 3840x1080. A 1100x720 window the user dragged
	// to the left monitor stays there.
	x, y := ClampToVirtual(-1920, 0, 3840, 1080, 1100, 720, -1800, 100)
	if x != -1800 || y != 100 {
		t.Fatalf("left-monitor position clamped to %d,%d, want -1800,100", x, y)
	}
	// Past the far edges clamps inside the virtual rect.
	x, y = ClampToVirtual(-1920, 0, 3840, 1080, 1100, 720, 5000, 5000)
	if x != 820 || y != 360 {
		t.Fatalf("far-edge clamp = %d,%d, want 820,360", x, y)
	}
	// Past the negative origin clamps to the origin.
	x, y = ClampToVirtual(-1920, -200, 3840, 1280, 48, 48, -9999, -9999)
	if x != -1920 || y != -200 {
		t.Fatalf("origin clamp = %d,%d, want -1920,-200", x, y)
	}
	// Degenerate virtual size falls back to a sane primary rect.
	x, y = ClampToVirtual(0, 0, 0, 0, 288, 52, 5000, 5000)
	if x != 1920-288 || y != 1080-52 {
		t.Fatalf("degenerate clamp = %d,%d, want %d,%d", x, y, 1920-288, 1080-52)
	}
	// Window larger than the virtual screen pins to the origin.
	x, y = ClampToVirtual(-100, -50, 800, 600, 1100, 720, 300, 300)
	if x != -100 || y != -50 {
		t.Fatalf("oversize clamp = %d,%d, want -100,-50", x, y)
	}
}
