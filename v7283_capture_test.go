package main

import (
	"image"
	"testing"

	"orbital-agent/internal/system"
)

// v7.28.3: bridge screenshot returned only the purple placeholder.
// Root causes: Orbital's own title counted as private, and mask
// coverage double-counted overlapping rects.
func TestOwnTitleNotPrivate(t *testing.T) {
	for _, title := range []string{"Orbital Agent", "orbitalagent", "Orbital Agent — Settings"} {
		if !system.IsOwnTitle(title) {
			t.Fatalf("%q should be own title", title)
		}
	}
	if system.IsOwnTitle("WhatsApp") || system.IsOwnTitle("Orbital Brain docs") {
		t.Fatal("non-own title misclassified")
	}
	rects := system.PrivateRects([]system.WindowRect{
		{Title: "Orbital Agent", Rect: image.Rect(0, 0, 1100, 720)},
		{Title: "WhatsApp", Rect: image.Rect(0, 0, 400, 400)},
	})
	if len(rects) != 1 {
		t.Fatalf("private rects = %d, want 1 (own window excluded)", len(rects))
	}
}

func TestMaskCoverageUnionNotDoubleCount(t *testing.T) {
	big := image.Rect(0, 0, 1100, 720) // Orbital big window, listed twice
	cov := system.MaskCoverage([]image.Rectangle{big, big}, 1920, 1080)
	if cov > 0.6 {
		t.Fatalf("coverage %.2f > 0.6: overlap double-counted, placeholder would trigger", cov)
	}
	if cov < 0.37 || cov > 0.39 {
		t.Fatalf("coverage %.3f, want ~0.382", cov)
	}
	// Truly mostly-private screen still exceeds the guard.
	full := image.Rect(0, 0, 1920, 1080)
	if system.MaskCoverage([]image.Rectangle{full}, 1920, 1080) <= 0.6 {
		t.Fatal("full private coverage must exceed guard")
	}
}

func TestOrdinaryNoApprovalAnyMode(t *testing.T) {
	// covered in security package tests; placeholder anchor
}
