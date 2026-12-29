package system

import "testing"

func TestTestPadGuardException(t *testing.T) {
	// Pad inside own panel: normal guard may refuse, test-pad guard allows
	// (bounds still checked).
	if ok, _ := ClickGuardTestPad(500, 500, "left"); !ok {
		t.Fatal("test pad click must be allowed")
	}
	if ok, _ := ClickGuardTestPad(999999, 500, "left"); ok {
		t.Fatal("out of bounds still refused")
	}
	if ok, _ := ClickGuardTestPad(500, 500, "bogus"); ok {
		t.Fatal("bad button still refused")
	}
	res := ActionSelfTest(500, 500)
	if !res.OK {
		t.Fatalf("selftest should pass off-windows: %+v", res)
	}
}
