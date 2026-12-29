package ui

import "testing"

// v3.6 photo-evidence regression tests (pure logic; real Edge/Win32
// behaviour remains untested off the user's laptop).

func TestStartupOpensExpandedPanel(t *testing.T) {
	// v4.1 photo fix: open as pill only (460x84), no dark square below;
	// expanded panel only when user expands.
	if StartupState != PillBar {
		t.Fatalf("startup state %s, want pill", StartupState)
	}
	m := NewManager(Callbacks{})
	defer m.Close()
	if m.PillState() != PillBar {
		t.Fatalf("manager starts %s, want pill", m.PillState())
	}
	if w, h := PillSize(PillBar); w != 288 || h != 52 {
		t.Fatalf("pill logical %dx%d, want 288x52", w, h)
	}
	if w, h := PillSize(PillExpanded); w != 340 || h != 440 {
		t.Fatalf("expanded logical %dx%d, want 340x440", w, h)
	}
}

func TestDPIScaledSizes(t *testing.T) {
	cases := []struct{ dpi, w, h int }{
		{96, 340, 440},  // 100%
		{120, 425, 550}, // 125%
		{144, 510, 660}, // 150%
		{0, 340, 440},   // unknown -> 96
		{192, 680, 880}, // 200%, big screen below
	}
	for _, c := range cases {
		w, h := PhysicalSize(PillExpanded, c.dpi, 3840, 2160)
		if w != c.w || h != c.h {
			t.Errorf("dpi %d: %dx%d, want %dx%d", c.dpi, w, h, c.w, c.h)
		}
	}
	// Short screen: height capped to screen-24, never clipped off-screen.
	if _, h := PhysicalSize(PillExpanded, 144, 1920, 900); h != 660 {
		t.Errorf("150%% on 900px screen h=%d, want 660", h)
	}
}

func TestClampKillsStripAndMaximized(t *testing.T) {
	// Photo 1: tiny strip (e.g. 460x40) clamps UP to the band minimum.
	w, h := ClampPhysicalSize(PillExpanded, 96, 1920, 1080, 340, 40)
	if w != 340 || h != 340 {
		t.Errorf("strip clamped to %dx%d, want 340x340", w, h)
	}
	// Photo 2: maximized 1920x1080 clamps DOWN to the band maximum.
	w, h = ClampPhysicalSize(PillExpanded, 96, 1920, 1080, 1920, 1080)
	if w != 360 || h != 480 {
		t.Errorf("maximized clamped to %dx%d, want 360x480", w, h)
	}
	if SizeInBand(PillExpanded, 96, 1920, 1080, 340, 40) {
		t.Error("strip must be out of band")
	}
	if SizeInBand(PillExpanded, 96, 1920, 1080, 1920, 1080) {
		t.Error("maximized must be out of band")
	}
	if !SizeInBand(PillExpanded, 120, 1920, 1080, 425, 550) {
		t.Error("125% expanded size must be in band")
	}
	// Pill/orb bands also reject strips.
	if _, h := ClampPhysicalSize(PillBar, 96, 1920, 1080, 320, 30); h != 46 {
		t.Errorf("pill strip h=%d, want 56", h)
	}
}

func TestMaximizeDisabledInStyles(t *testing.T) {
	normal := uint32(StyleCaption | StyleThickFrame | StyleMinimizeBox |
		StyleMaximizeBox | StyleSysMenu | StyleVisible)
	framed := FramelessStyle(normal)
	if framed&StyleMaximizeBox != 0 {
		t.Error("frameless style must remove WS_MAXIMIZEBOX")
	}
	if !StyleIsFrameless(framed) {
		t.Error("frameless style must verify as frameless")
	}
	fb := FallbackStyle(normal)
	if fb&StyleMaximizeBox != 0 {
		t.Error("fallback must remove WS_MAXIMIZEBOX")
	}
	if fb&StyleCaption == 0 || fb&StyleSysMenu == 0 {
		t.Error("fallback keeps caption/close so user is never stuck")
	}
}

func TestSelectWindowCandidatePIDClassVisible(t *testing.T) {
	cands := []WindowCandidate{
		{Hwnd: 1, PID: 111, Visible: true, Class: "CabinetWClass", Title: "Orbital"},              // Explorer folder
		{Hwnd: 2, PID: 222, Visible: true, Class: "Chrome_WidgetWin_1", Title: "Orbital"},         // other browser/process
		{Hwnd: 3, PID: 333, Visible: false, Class: "Chrome_WidgetWin_1", Title: "Orbital"},        // hidden
		{Hwnd: 4, PID: 333, Visible: true, Class: "Chrome_WidgetWin_1", Title: "Orbital"},         // ours
		{Hwnd: 5, PID: 333, Visible: true, Class: "Chrome_WidgetWin_1", Title: "Some other page"}, // wrong title
	}
	if got := SelectWindowCandidate(cands, "Orbital", 333); got != 4 {
		t.Fatalf("selected %d, want 4 (PID+visible+class+title)", got)
	}
	if got := SelectWindowCandidate(cands, "Orbital", 999); got != 0 {
		t.Fatalf("unknown PID selected %d, want 0 (never style wrong window)", got)
	}
	if got := SelectWindowCandidate(cands, "Orbital", 0); got != 2 {
		t.Fatalf("no-PID selected %d, want first browser-class match 2", got)
	}
	if IsBrowserWindowClass("CabinetWClass") || !IsBrowserWindowClass("Chrome_WidgetWin_0") {
		t.Error("browser class check wrong")
	}
}
