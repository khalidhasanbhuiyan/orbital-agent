package ui

import "testing"

func TestCollapseOnOutsideClickGuards(t *testing.T) {
	if !ShouldCollapseOnOutsideClick(PillExpanded, CollapseGuards{}) {
		t.Fatal("expanded idle must collapse")
	}
	for _, g := range []CollapseGuards{
		{Recording: true}, {Working: true}, {Approval: true}, {Typing: true},
	} {
		if ShouldCollapseOnOutsideClick(PillExpanded, g) {
			t.Fatalf("guard %+v must block collapse", g)
		}
	}
	if ShouldCollapseOnOutsideClick(PillBar, CollapseGuards{}) {
		t.Fatal("pill must not collapse further")
	}
	m := NewManager(Callbacks{})
	_ = m.ResizePill(PillExpanded)
	if !m.CollapseOnOutsideClick() || m.PillState() != PillBar {
		t.Fatal("manager collapse expanded->pill")
	}
	_ = m.ResizePill(PillExpanded)
	m.SetCollapseGuards(CollapseGuards{Recording: true})
	if m.CollapseOnOutsideClick() || m.PillState() != PillExpanded {
		t.Fatal("recording guard must keep expanded")
	}
}
