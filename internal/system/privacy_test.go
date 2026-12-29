package system

import (
	"image"
	"image/color"
	"testing"
)

// Audit #6: background private windows must be selected for masking, not
// only the foreground one.
func TestPrivateRectsIncludesBackground(t *testing.T) {
	wins := []WindowRect{
		{Title: "Notepad - notes", Rect: image.Rect(0, 0, 800, 600)},
		{Title: "WhatsApp", Rect: image.Rect(900, 100, 1600, 900)}, // background
		{Title: "bKash Payment - Chrome", Rect: image.Rect(100, 700, 700, 1000)},
		{Title: "Orbital", Rect: image.Rect(740, 12, 1180, 88)}, // own pill-ish
		{Title: "Empty", Rect: image.Rect(0, 0, 0, 0)},
	}
	rects := PrivateRects(wins)
	if len(rects) != 2 {
		t.Fatalf("PrivateRects=%v want WhatsApp+bKash only (Orbital title alone is not blocked)", rects)
	}
}

func TestMaskRectsPaintsScaledAndClips(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 960, 540))
	white := color.RGBA{255, 255, 255, 255}
	for y := 0; y < 540; y++ {
		for x := 0; x < 960; x++ {
			img.SetRGBA(x, y, white)
		}
	}
	// Pill rect at top-center of a 1920x1080 screen -> 370..590 x, 6..44 y at half scale.
	MaskRects(img, []image.Rectangle{image.Rect(740, 12, 1180, 88)}, 1920, 1080)
	if got := img.RGBAAt(480, 25); got == white {
		t.Fatal("pill centre must be masked")
	}
	if got := img.RGBAAt(100, 400); got != white {
		t.Fatal("outside rect must stay untouched")
	}
	// Off-screen / degenerate rects must not panic or paint.
	MaskRects(img, []image.Rectangle{image.Rect(-500, -500, -10, -10), image.Rect(5, 5, 5, 5)}, 1920, 1080)
	MaskRects(nil, nil, 0, 0)
}

func TestMaskCoveragePlaceholderThreshold(t *testing.T) {
	full := []image.Rectangle{image.Rect(0, 0, 1920, 1080)}
	if MaskCoverage(full, 1920, 1080) < 0.99 {
		t.Fatal("full-screen private window must exceed placeholder threshold")
	}
	small := []image.Rectangle{image.Rect(740, 12, 1180, 88)}
	if MaskCoverage(small, 1920, 1080) > 0.6 {
		t.Fatal("pill rect must not trigger full placeholder")
	}
	if MaskCoverage(nil, 1920, 1080) != 0 {
		t.Fatal("no rects = no coverage")
	}
}

func TestOwnRectProviderUsedInMaskSet(t *testing.T) {
	SetOwnWindowRectProvider(func() []image.Rectangle {
		return []image.Rectangle{image.Rect(740, 12, 1180, 88)}
	})
	defer SetOwnWindowRectProvider(nil)
	rects := maskRectsNow()
	found := false
	for _, r := range rects {
		if r == image.Rect(740, 12, 1180, 88) {
			found = true
		}
	}
	if !found {
		t.Fatalf("own pill rect missing from mask set: %v", rects)
	}
}
