package system

import "testing"

func TestAnimEasingAndGlide(t *testing.T) {
	if EaseInOutCubic(0) != 0 || EaseInOutCubic(1) != 1 || EaseInOutCubic(0.5) != 0.5 {
		t.Fatal("easing endpoints/midpoint wrong")
	}
	prev := -1.0
	for i := 0; i <= 20; i++ {
		v := EaseInOutCubic(float64(i) / 20)
		if v < prev {
			t.Fatal("easing must be monotonic")
		}
		prev = v
	}
	if x, y := GlidePoint(0, 0, 100, 200, 1); x != 100 || y != 200 {
		t.Fatalf("glide end %d,%d", x, y)
	}
	if x, y := GlidePoint(10, 10, 110, 210, 0); x != 10 || y != 10 {
		t.Fatalf("glide start %d,%d", x, y)
	}
	if GlideDurationMs(0) < 450 || GlideDurationMs(100000) > 950 {
		t.Fatal("glide duration clamp wrong")
	}
}

func TestScrollChunksSumExact(t *testing.T) {
	for _, d := range []int{-1200, -360, -120, -1, 1, 120, 360, 1200} {
		sum := 0
		for _, c := range ScrollChunks(d) {
			sum += c
			if (d > 0) != (c > 0) {
				t.Fatalf("chunk sign wrong delta=%d chunk=%d", d, c)
			}
		}
		if sum != d {
			t.Fatalf("chunks sum %d != delta %d", sum, d)
		}
	}
	if ScrollChunks(0) != nil {
		t.Fatal("zero delta must produce no chunks")
	}
}

func TestCompanionHookAndArc(t *testing.T) {
	got := ""
	SetCompanionHook(func(x, y int, kind string) { got = kind })
	CompanionEvent(10, 10, "pulse")
	SetCompanionHook(nil)
	if got != "pulse" {
		t.Fatal("companion hook not called")
	}
	mx, my := GlidePoint(0, 0, 1000, 0, 0.5)
	if mx < 480 || mx > 520 || my == 0 {
		t.Fatalf("arc midpoint %d,%d", mx, my)
	}
}
