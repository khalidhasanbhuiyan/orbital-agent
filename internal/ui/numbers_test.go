package ui

import (
	"fmt"
	"strings"
	"testing"
)

func TestOverlayNumbersValidate(t *testing.T) {
	cmd, err := OverlayCmd{
		Kind: " Numbers ",
		Items: []OverlayItem{
			{Num: 1, X: -20, Y: 50, Label: " Save "},
			{Num: 2, X: 5000, Y: 99999},
			{Num: 3, X: 100, Y: 100, Label: strings.Repeat("x", 100)},
		},
	}.Validate(1920, 1080)
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Kind != OverlayNumbers || len(cmd.Items) != 3 {
		t.Fatalf("cmd = %+v", cmd)
	}
	if cmd.Items[0].X != 0 || cmd.Items[0].Label != "Save" {
		t.Errorf("item 0 not clamped/trimmed: %+v", cmd.Items[0])
	}
	if cmd.Items[1].X != 1919 || cmd.Items[1].Y != 1079 {
		t.Errorf("item 1 not clamped on-screen: %+v", cmd.Items[1])
	}
	if len([]rune(cmd.Items[2].Label)) != overlayMaxLabelRunes {
		t.Errorf("label not capped: %d runes", len([]rune(cmd.Items[2].Label)))
	}
	// Valid unique numbers are preserved as given (caller numbering).
	if cmd.Items[0].Num != 1 || cmd.Items[2].Num != 3 {
		t.Errorf("numbers changed: %+v", cmd.Items)
	}
}

func TestOverlayNumbersCapAndRenumber(t *testing.T) {
	items := make([]OverlayItem, 0, 100)
	for i := 0; i < 100; i++ {
		items = append(items, OverlayItem{Num: i + 1, X: i, Y: i})
	}
	cmd, err := OverlayCmd{Kind: OverlayNumbers, Items: items}.Validate(1920, 1080)
	if err != nil {
		t.Fatal(err)
	}
	if len(cmd.Items) != MaxOverlayItems {
		t.Fatalf("items = %d, want cap %d", len(cmd.Items), MaxOverlayItems)
	}
	if len(items) != 100 || items[0].Num != 1 {
		t.Error("Validate mutated the caller's slice")
	}

	// Duplicate / missing / absurd numbers renumber the whole set 1..N
	// so badges can never collide or overflow the badge.
	cmd, err = OverlayCmd{Kind: OverlayNumbers, Items: []OverlayItem{
		{Num: 5, X: 1, Y: 1},
		{Num: 5, X: 2, Y: 2},
		{Num: 0, X: 3, Y: 3},
		{Num: 10000, X: 4, Y: 4},
	}}.Validate(1920, 1080)
	if err != nil {
		t.Fatal(err)
	}
	for i, item := range cmd.Items {
		if item.Num != i+1 {
			t.Errorf("renumbered[%d].Num = %d, want %d", i, item.Num, i+1)
		}
	}

	if _, err := (OverlayCmd{Kind: OverlayNumbers}).Validate(1920, 1080); err == nil {
		t.Error("numbers without items must error")
	}
}

func TestOverlayLabelAndItemsDroppedElsewhere(t *testing.T) {
	cmd, err := OverlayCmd{Kind: OverlayLabel, X: 10, Y: 10, Text: "Save button"}.Validate(1920, 1080)
	if err != nil || cmd.Kind != OverlayLabel || cmd.Text != "Save button" {
		t.Errorf("label = %+v, %v", cmd, err)
	}
	if _, err := (OverlayCmd{Kind: OverlayLabel, X: 1, Y: 1}).Validate(1920, 1080); err == nil {
		t.Error("label without text must error")
	}
	// Items belong to numbers only; other kinds drop them so a stale
	// badge set can never ride along on a later circle/pointer.
	cmd, err = OverlayCmd{Kind: OverlayPointer, X: 5, Y: 5,
		Items: []OverlayItem{{Num: 1, X: 1, Y: 1}}}.Validate(1920, 1080)
	if err != nil || cmd.Items != nil {
		t.Errorf("pointer items not dropped: %+v, %v", cmd, err)
	}
	if !OverlayNumbers.Valid() || !OverlayLabel.Valid() {
		t.Error("new kinds must be Valid")
	}
}

func TestManagerRecordsNumbersAndLabel(t *testing.T) {
	m := NewManager(Callbacks{})
	defer m.Close()
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	items := make([]OverlayItem, 0, 3)
	for i := 0; i < 3; i++ {
		items = append(items, OverlayItem{
			Num: i + 1, X: 100 + i*50, Y: 100,
			Label: fmt.Sprintf("Item %d", i+1),
		})
	}
	if err := m.Overlay(OverlayCmd{Kind: OverlayNumbers, Items: items, DurationMS: 6000}); err != nil {
		t.Fatal(err)
	}
	last, ok := m.LastOverlay()
	if !ok || last.Kind != OverlayNumbers || len(last.Items) != 3 || last.Items[2].Num != 3 {
		t.Fatalf("LastOverlay = %+v, %v", last, ok)
	}
	// Mutating the returned copy must not corrupt the recorded command.
	last.Items[0].Num = 99
	again, _ := m.LastOverlay()
	if again.Items[0].Num != 1 {
		t.Errorf("recorded items corrupted via returned slice: %+v", again.Items[0])
	}
	if err := m.Overlay(OverlayCmd{Kind: OverlayLabel, X: 10, Y: 10, Text: "Save"}); err != nil {
		t.Fatal(err)
	}
	if last, _ := m.LastOverlay(); last.Kind != OverlayLabel || last.Items != nil {
		t.Errorf("label LastOverlay = %+v", last)
	}
	if err := m.ClearOverlay(); err != nil {
		t.Fatal(err)
	}
	if last, _ := m.LastOverlay(); last.Kind != OverlayClear || last.Items != nil {
		t.Errorf("clear LastOverlay = %+v", last)
	}
}

func TestOrbNoActivateExStyle(t *testing.T) {
	if MaxOverlayItems != 20 {
		t.Fatalf("MaxOverlayItems = %d, want 20", MaxOverlayItems)
	}
	orb := WindowExStyle(PillOrb, 0)
	if orb&ExStyleNoActivate == 0 {
		t.Fatal("orb must carry WS_EX_NOACTIVATE")
	}
	for _, s := range []PillState{PillBar, PillAsk, PillExpanded, PillListening, PillWorking, PillBig} {
		if ex := WindowExStyle(s, ExStyleNoActivate); ex&ExStyleNoActivate != 0 {
			t.Errorf("state %s must clear WS_EX_NOACTIVATE", s)
		}
	}
	if !ExStyleMatchesState(PillOrb, orb) {
		t.Fatal("orb ex-style must match its state")
	}
}
