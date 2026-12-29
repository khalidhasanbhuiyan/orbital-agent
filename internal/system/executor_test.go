package system

import "testing"

func TestNormalizeAbsoluteDPI(t *testing.T) {
	if x, y := NormalizeAbsolute(0, 0, 0, 0, 1920, 1080); x != 0 || y != 0 {
		t.Fatalf("origin %d,%d", x, y)
	}
	if x, y := NormalizeAbsolute(1919, 1079, 0, 0, 1920, 1080); x != 65535 || y != 65535 {
		t.Fatalf("far corner %d,%d", x, y)
	}
	// Secondary monitor left of primary: negative origin.
	if x, _ := NormalizeAbsolute(-1920, 0, -1920, 0, 3840, 1080); x != 0 {
		t.Fatalf("virtual origin x=%d", x)
	}
	if x, _ := NormalizeAbsolute(960, 0, 0, 0, 1920, 1080); x < 32000 || x > 33500 {
		t.Fatalf("mid x=%d", x)
	}
}
