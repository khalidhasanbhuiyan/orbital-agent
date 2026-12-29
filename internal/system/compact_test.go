package system

import (
	"image"
	"image/color"
	"math/rand"
	"strings"
	"testing"
	"unicode/utf8"
)

// v5.8: observe frame must fit the tunnel byte budget even for a
// noisy full-HD-ish screen (IncompleteRead root cause).
func TestEncodeCompactFitsBudget(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 960, 540))
	rng := rand.New(rand.NewSource(7))
	for y := 0; y < 540; y++ {
		for x := 0; x < 960; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(rng.Intn(256)), uint8(rng.Intn(256)), uint8(rng.Intn(256)), 255})
		}
	}
	f, err := encodeCompact(img, 1920, 1080, false, 9_000)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.JPEG) > 9_000 {
		t.Fatalf("jpeg %d bytes over budget", len(f.JPEG))
	}
	if f.Width > 960 || f.SourceWidth != 1920 {
		t.Fatalf("dims %dx%d src %d", f.Width, f.Height, f.SourceWidth)
	}
}

// v5.9: whole observe JSON (base64 JPEG + text) must stay <16KB (v6.4 live truncation)
// so trycloudflare does not truncate at ~64KB.
func TestObserveJSONUnder16KB(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 960, 540))
	rng := rand.New(rand.NewSource(11))
	for y := 0; y < 540; y++ {
		for x := 0; x < 960; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(rng.Intn(256)), uint8(rng.Intn(256)), uint8(rng.Intn(256)), 255})
		}
	}
	f, err := encodeCompact(img, 1920, 1080, false, 9_000)
	if err != nil {
		t.Fatal(err)
	}
	b64 := (len(f.JPEG) + 2) / 3 * 4
	total := b64 + 4096 // stats + capped windows + JSON overhead allowance
	if total > 16_384 {
		t.Fatalf("observe JSON ~%d bytes (jpeg %d) over 16KB", total, len(f.JPEG))
	}
}

// Low compact qualities must really encode low (not clamp to 30), and
// an impossible budget must error instead of returning oversize.
func TestEncodeJPEGLowQualityAndCompactOversize(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 320, 180))
	rng := rand.New(rand.NewSource(3))
	for y := 0; y < 180; y++ {
		for x := 0; x < 320; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(rng.Intn(256)), uint8(rng.Intn(256)), uint8(rng.Intn(256)), 255})
		}
	}
	lo, err := encodeJPEG(img, 10)
	if err != nil {
		t.Fatal(err)
	}
	hi, err := encodeJPEG(img, 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(lo) >= len(hi) {
		t.Fatalf("quality 10 (%d bytes) not smaller than quality 30 (%d): clamp still active", len(lo), len(hi))
	}
	if _, err := encodeCompact(img, 1920, 1080, false, 10); err == nil {
		t.Fatal("impossible budget must error, not return oversize frame")
	}
	f, err := encodeCompact(img, 1920, 1080, false, 3_000)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.JPEG) > 3_000 {
		t.Fatalf("jpeg %d over 3000 budget", len(f.JPEG))
	}
}

// Bangla truncation must stay valid UTF-8 within the byte budget.
func TestTruncateUTF8Bangla(t *testing.T) {
	title := strings.Repeat("অরবিটাল", 30) // 3 bytes/rune
	got := TruncateUTF8(title, 60)
	if len(got) > 60 || !utf8.ValidString(got) || got == "" {
		t.Fatalf("title truncation corrupted: %d bytes valid=%v %q", len(got), utf8.ValidString(got), got)
	}
	if TruncateUTF8("abc", 60) != "abc" || TruncateUTF8(title, 0) != "" {
		t.Fatal("short/zero truncation wrong")
	}
	out := truncateOut(strings.Repeat("বাংলা ", 1000))
	if !utf8.ValidString(out) || len(out) > 4000+len("\n...(truncated)") {
		t.Fatalf("truncateOut corrupted/oversize: %d bytes", len(out))
	}
}
