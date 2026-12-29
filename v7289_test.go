package main

import (
	"testing"
	"time"

	"orbital-agent/internal/config"
	"orbital-agent/internal/fastcmd"
	"orbital-agent/internal/system"
	"orbital-agent/internal/ui"
)

// v7.28.12: Opensky 4 approved + manual GUI priority.
func TestV7289Version(t *testing.T) {
	if config.Version != "7.28.14" {
		t.Fatalf("version %q, want 7.28.12", config.Version)
	}
	if numbersTTL != 20*time.Second {
		t.Fatalf("numbersTTL %v, want 20s", numbersTTL)
	}
}

func TestV7289BanglaFastCommands(t *testing.T) {
	cases := map[string]fastcmd.Kind{
		"নিচে স্ক্রল করো":       fastcmd.KindScroll,
		"উপরে স্ক্রল করো":       fastcmd.KindScroll,
		"একটু নিচে স্ক্রল করো":  fastcmd.KindScroll,
		"আরো একটু":              fastcmd.KindScrollMore,
		"ডাউনলোড খোলো":          fastcmd.KindOpenFolder,
		"ডেস্কটপ খোলো":          fastcmd.KindOpenFolder,
		"পরের ট্যাবে যাও":       fastcmd.KindNextTab,
		"আগের ট্যাব":            fastcmd.KindPreviousTab,
		"জুম বড় করো":           fastcmd.KindZoomIn,
		"ডাবল ক্লিক করো":        fastcmd.KindDoubleClick,
		"স্ক্রিনশট নাও":         fastcmd.KindScreenshot,
		"নম্বর দেখাও":           fastcmd.KindShowNumbers,
		"নম্বর লুকাও":           fastcmd.KindHideNumbers,
		"বোল্ড করো":             fastcmd.KindBold,
		"niche namo":            fastcmd.KindScroll,
		"aro niche scroll koro": fastcmd.KindScroll,
		"দুই নম্বরে ক্লিক করো":  fastcmd.KindClickNumber,
		"২ নম্বরে ক্লিক করো":    fastcmd.KindClickNumber,
		"লেখো hello":            fastcmd.KindType,
	}
	for text, want := range cases {
		cmd, ok := fastcmd.Parse(text)
		if !ok || cmd.Kind != want {
			t.Errorf("Parse(%q) = %+v ok=%v, want kind %s", text, cmd, ok, want)
		}
	}
	// Gates still hold in Bangla script.
	for _, text := range []string{
		"নিচে স্ক্রল করো না", "কিভাবে স্ক্রল করব", "স্ক্রল কেন করব",
	} {
		if _, ok := fastcmd.Parse(text); ok {
			t.Errorf("Parse(%q) must be gated", text)
		}
	}
}

func TestV7289NumberBadgeCrowdedDrop(t *testing.T) {
	els := []system.UIElement{
		{Name: "A", ControlType: "Button", X: 100, Y: 100, W: 40, H: 30},
		{Name: "B", ControlType: "Button", X: 110, Y: 105, W: 40, H: 30}, // badge overlaps A
		{Name: "C", ControlType: "Button", X: 300, Y: 100, W: 40, H: 30},
	}
	got := system.Numbered(els)
	if len(got) != 2 || got[0].Element.Name != "A" || got[1].Element.Name != "C" ||
		got[0].Num != 1 || got[1].Num != 2 {
		t.Fatalf("crowded badge not dropped/renumbered: %+v", got)
	}
	// Numbers overlay may live the full 20s; other overlays stay capped.
	cmd, err := ui.OverlayCmd{Kind: ui.OverlayNumbers, DurationMS: 20000,
		Items: []ui.OverlayItem{{Num: 1, X: 10, Y: 10}}}.Validate(1920, 1080)
	if err != nil || cmd.DurationMS != 20000 {
		t.Fatalf("numbers duration = %d err=%v, want 20000", cmd.DurationMS, err)
	}
	cmd, _ = ui.OverlayCmd{Kind: ui.OverlayNote, Text: "x", DurationMS: 20000}.Validate(1920, 1080)
	if cmd.DurationMS != 10000 {
		t.Fatalf("note duration = %d, want cap 10000", cmd.DurationMS)
	}
}
