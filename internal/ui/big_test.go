package ui

import "testing"

// v7.23 big chat window (Windows-only in JS; Go state shared).
func TestPillBigStateSizeTransitions(t *testing.T) {
	if !PillBig.Valid() || PillBig != "big" {
		t.Fatalf("PillBig = %q valid=%v", PillBig, PillBig.Valid())
	}
	if w, h := PillSize(PillBig); w != 1100 || h != 720 {
		t.Fatalf("big logical %dx%d, want 1100x720", w, h)
	}
	for _, from := range []PillState{PillOrb, PillBar, PillAsk, PillExpanded, PillListening, PillWorking} {
		if !CanPillTransition(from, PillBig) {
			t.Errorf("%s -> big rejected", from)
		}
		if !CanPillTransition(PillBig, from) {
			t.Errorf("big -> %s rejected", from)
		}
	}
	if CanPillTransition(PillOrb, PillWorking) {
		t.Error("orb -> working must stay rejected")
	}
	m := NewPillMachine(PillBig)
	if got := m.Toggle(); got != PillOrb {
		t.Errorf("toggle from big = %s, want orb", got)
	}
}

func TestPillBigBandScreenClampCentre(t *testing.T) {
	if w, h := PhysicalSize(PillBig, 96, 1920, 1080); w != 1100 || h != 720 {
		t.Errorf("big physical %dx%d, want 1100x720", w, h)
	}
	// Small screen: capped inside screen, never strip/maximized.
	w, h := PhysicalSize(PillBig, 96, 800, 600)
	if w > 784 || h > 576 || w < 320 || h < 240 {
		t.Errorf("big small-screen %dx%d out of clamp", w, h)
	}
	// v7.28.12 user drag-resize: any size above 720x480 min, screen cap only.
	if w, h := ClampPhysicalSize(PillBig, 96, 1920, 1080, 1500, 950); w != 1500 || h != 950 {
		t.Errorf("big user size %dx%d, want kept 1500x950", w, h)
	}
	if w, h := ClampPhysicalSize(PillBig, 96, 1920, 1080, 400, 300); w != 720 || h != 480 {
		t.Errorf("big min clamp %dx%d, want 720x480", w, h)
	}
	if !StyleMatchesState(PillBig, WindowStyleFor(PillBig, StyleCaption)) {
		t.Error("big style must carry thick-frame resize border")
	}
	if StyleMatchesState(PillOrb, WindowStyleFor(PillBig, StyleCaption)) {
		t.Error("orb must not carry thick-frame")
	}
	if x, y := CenterPosition(1920, 1080, 1100, 720); x != 410 || y != 180 {
		t.Errorf("big centre %d,%d, want 410,180", x, y)
	}
	if x, y := CenterPosition(800, 600, 784, 576); x != 8 || y != 12 {
		t.Errorf("big small centre %d,%d, want 8,12", x, y)
	}
}

func TestBigNeverCollapsesOnOutsideClick(t *testing.T) {
	if ShouldCollapseOnOutsideClick(PillBig, CollapseGuards{}) {
		t.Error("big must never collapse on outside click")
	}
	if !ShouldCollapseOnOutsideClick(PillExpanded, CollapseGuards{}) {
		t.Error("expanded collapse regressed")
	}
	mgr := NewManager(Callbacks{})
	defer mgr.Close()
	if err := mgr.ResizePill(PillBig); err != nil {
		t.Fatal(err)
	}
	if mgr.CollapseOnOutsideClick() {
		t.Error("manager collapsed big on outside click")
	}
	if mgr.PillState() != PillBig {
		t.Errorf("state = %s, want big", mgr.PillState())
	}
}
