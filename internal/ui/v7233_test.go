package ui

import "testing"

// v7.23.3: big is a normal window; floating states stay topmost.
func TestV7233NormalWindowExStyleAndZOrder(t *testing.T) {
	if !IsNormalWindowState(PillBig) {
		t.Fatal("big must be the normal-window state")
	}
	for _, s := range []PillState{PillOrb, PillBar, PillAsk, PillExpanded, PillListening, PillWorking} {
		if IsNormalWindowState(s) {
			t.Fatalf("%s must stay floating", s)
		}
		if ZOrderFor(s) != ZOrderTopmost {
			t.Fatalf("%s z-order = %d, want topmost", s, ZOrderFor(s))
		}
		ex := WindowExStyle(s, ExStyleAppWindow|0x00080000)
		if ex&ExStyleTopmost == 0 || ex&ExStyleToolWindow == 0 || ex&ExStyleAppWindow != 0 {
			t.Fatalf("%s ex-style %#x: want topmost|toolwindow, no appwindow", s, ex)
		}
		if ex&0x00080000 == 0 {
			t.Fatalf("%s ex-style lost unrelated bits: %#x", s, ex)
		}
		if !ExStyleMatchesState(s, ex) || ExStyleMatchesState(PillBig, ex) {
			t.Fatalf("%s ex-style match check wrong", s)
		}
	}
	if ZOrderFor(PillBig) != ZOrderNoTopmost {
		t.Fatal("big z-order must be HWND_NOTOPMOST")
	}
	ex := WindowExStyle(PillBig, ExStyleTopmost|ExStyleToolWindow)
	if ex&ExStyleTopmost != 0 || ex&ExStyleToolWindow != 0 || ex&ExStyleAppWindow == 0 {
		t.Fatalf("big ex-style %#x: want appwindow only", ex)
	}
}

func TestV7233AskHeightFitsConnectStrip(t *testing.T) {
	if AskLogicalH != 236 {
		t.Fatalf("Ask height %d, want 236", AskLogicalH)
	}
	if !SizeInBand(PillAsk, 96, 1920, 1080, AskLogicalW, AskLogicalH) {
		t.Fatal("Ask logical size must be in band")
	}
}

func TestV7233StubMinimizeMaximizeNoSnapBig(t *testing.T) {
	m := NewManager(Callbacks{})
	defer m.Close()
	if err := m.ResizePill(PillBig); err != nil {
		t.Fatal(err)
	}
	if _, _, zone, err := m.MovePill(30, 400, true); err != nil || zone != SnapNone {
		t.Fatalf("big drag must not snap: zone=%s err=%v", zone, err)
	}
	max, err := m.ToggleMaximize()
	if err != nil || !max || !m.Maximized() {
		t.Fatalf("maximize: %v %v", max, err)
	}
	if x, y, _, _ := m.MovePill(50, 50, true); x != 440 || y != 580 {
		// maximized: position unchanged (centre 410,180 + drag 30,400)
		t.Fatalf("maximized drag moved window to %d,%d", x, y)
	}
	if max, _ := m.ToggleMaximize(); max {
		t.Fatal("second toggle must restore")
	}
	if err := m.MinimizeWindow(); err != nil {
		t.Fatal(err)
	}
	if err := m.ResizePill(PillOrb); err != nil {
		t.Fatal(err)
	}
	if max, _ := m.ToggleMaximize(); max {
		t.Fatal("orb must never maximize")
	}
	if m.CloseRequestSeq() != 0 {
		t.Fatal("no close gate off Windows")
	}
}
