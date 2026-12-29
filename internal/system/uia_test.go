package system

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
)

func TestFindByNameExactAndFuzzy(t *testing.T) {
	elements := []UIElement{
		{Name: "File", ControlType: "MenuItem", X: 0, Y: 0, W: 40, H: 24},
		{Name: "&Save", ControlType: "Button", X: 100, Y: 50, W: 80, H: 32, Invoke: true},
		{Name: "Save As", ControlType: "MenuItem", X: 0, Y: 30, W: 120, H: 24},
		{Name: "Search the web", ControlType: "Edit", X: 200, Y: 10, W: 300, H: 36},
		{Name: "Settings", ControlType: "Text", X: 0, Y: 100, W: 400, H: 200},
		{Name: "Settings", ControlType: "Button", X: 10, Y: 110, W: 90, H: 32, Invoke: true},
	}
	cases := []struct {
		query string
		want  string
	}{
		{"Save", "&Save"},                  // exact beats "Save As" prefix
		{"click the Save button", "&Save"}, // verb/article/type-word stripped
		{"save as", "Save As"},             // case-insensitive exact
		{"seve", "&Save"},                  // one-typo voice transcription
		{"search", "Search the web"},       // word-prefix
		{"web search", "Search the web"},   // token order swapped
		{"settings", "Settings"},           // clickable wins over same-named Text
	}
	for _, c := range cases {
		got, ok := FindByName(elements, c.query)
		if !ok || got.Name != c.want {
			t.Errorf("FindByName(%q) = %+v, %v; want name %q", c.query, got, ok, c.want)
		}
	}
	// The Settings match must be the Button, not the big Text block.
	if got, _ := FindByName(elements, "settings"); got.ControlType != "Button" {
		t.Errorf("settings matched %s, want Button", got.ControlType)
	}
	for _, q := range []string{"", "   ", "print preview", "xyzzy"} {
		if got, ok := FindByName(elements, q); ok {
			t.Errorf("FindByName(%q) = %+v, want no match", q, got)
		}
	}
}

func TestNumberedFiltersAndCaps(t *testing.T) {
	elements := []UIElement{
		{Name: "Title", ControlType: "Text", X: 0, Y: 0, W: 100, H: 20},
		{Name: "OK", ControlType: "Button", X: 10, Y: 10, W: 80, H: 32},
		{Name: "OK", ControlType: "Button", X: 10, Y: 10, W: 80, H: 32}, // exact duplicate
		{Name: "Hidden", ControlType: "Button", X: 0, Y: 0, W: 0, H: 0},
		{Name: "", ControlType: "Edit", X: 0, Y: 50, W: 200, H: 30},
		{Name: "Home", ControlType: "ControlType.Hyperlink", X: 0, Y: 90, W: 60, H: 20},
		{Name: "Pane", ControlType: "Pane", X: 0, Y: 0, W: 800, H: 600},
	}
	numbered := Numbered(elements)
	if len(numbered) != 3 {
		t.Fatalf("Numbered = %d items %+v, want 3", len(numbered), numbered)
	}
	for i, n := range numbered {
		if n.Num != i+1 {
			t.Errorf("numbered[%d].Num = %d, want %d", i, n.Num, i+1)
		}
	}
	if numbered[0].Element.Name != "OK" || numbered[1].Element.ControlType != "Edit" ||
		numbered[2].Element.Name != "Home" {
		t.Errorf("unexpected order: %+v", numbered)
	}

	many := make([]UIElement, 0, 100)
	for i := 0; i < 100; i++ {
		many = append(many, UIElement{
			Name: fmt.Sprintf("B%d", i), ControlType: "Button",
			X: i * 10, Y: 0, W: 8, H: 8,
		})
	}
	if got := Numbered(many); len(got) != MaxNumberedElements {
		t.Errorf("Numbered(100 buttons) = %d, want cap %d", len(got), MaxNumberedElements)
	}
}

func TestParseElementsJSON(t *testing.T) {
	array := `[{"name":"Save","controlType":"Button","x":10.4,"y":20.6,"w":80,"h":32,"invoke":true},
		{"name":"Gone","controlType":"Button","x":0,"y":0,"w":0,"h":0,"invoke":false}]`
	els, err := ParseElementsJSON([]byte(array))
	if err != nil || len(els) != 1 {
		t.Fatalf("array: els=%+v err=%v, want 1 element", els, err)
	}
	if els[0].X != 10 || els[0].Y != 21 || !els[0].Invoke {
		t.Errorf("float coords not rounded: %+v", els[0])
	}

	// PowerShell unrolls one-element arrays into a bare object.
	single := `{"name":"OK","controlType":"ControlType.Button","x":-100,"y":5,"w":70,"h":30,"invoke":false}`
	els, err = ParseElementsJSON([]byte("\ufeff" + single))
	if err != nil || len(els) != 1 || els[0].ControlType != "Button" || els[0].X != -100 {
		t.Errorf("single object: els=%+v err=%v", els, err)
	}

	for _, empty := range []string{"", "  ", "null", "[]"} {
		els, err = ParseElementsJSON([]byte(empty))
		if err != nil || len(els) != 0 {
			t.Errorf("ParseElementsJSON(%q) = %+v, %v; want empty", empty, els, err)
		}
	}
	if _, err := ParseElementsJSON([]byte("[{not json")); err == nil {
		t.Error("malformed JSON must error, not return empty")
	}

	// Cap at MaxUIElements.
	var b strings.Builder
	b.WriteString("[")
	for i := 0; i < MaxUIElements+50; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"name":"B%d","controlType":"Button","x":%d,"y":0,"w":8,"h":8}`, i, i)
	}
	b.WriteString("]")
	els, err = ParseElementsJSON([]byte(b.String()))
	if err != nil || len(els) != MaxUIElements {
		t.Errorf("cap: len=%d err=%v, want %d", len(els), err, MaxUIElements)
	}
}

func TestRecheckPointAndElement(t *testing.T) {
	save := UIElement{Name: "Save", ControlType: "Button", X: 100, Y: 50, W: 80, H: 32}
	label := UIElement{Name: "Save", ControlType: "Text", X: 100, Y: 50, W: 80, H: 32}
	cx, cy := save.Center()

	if !RecheckPoint([]UIElement{save}, cx, cy) {
		t.Error("point inside clickable element must recheck true")
	}
	if RecheckPoint([]UIElement{save}, save.X+save.W, cy) {
		t.Error("right edge is exclusive")
	}
	if RecheckPoint([]UIElement{label}, cx, cy) {
		t.Error("non-clickable element must not satisfy recheck")
	}
	if RecheckPoint(nil, cx, cy) {
		t.Error("empty enumeration must recheck false")
	}

	// Same element, moved slightly, point still inside: identity holds.
	moved := save
	moved.X += 10
	if !RecheckElement(save, []UIElement{moved}, cx, cy) {
		t.Error("same named element still containing point must pass")
	}
	// A different button slid under the point: point check passes,
	// identity check must fail (this is the close-up recheck's job).
	other := UIElement{Name: "Delete", ControlType: "Button", X: 100, Y: 50, W: 80, H: 32}
	if !RecheckPoint([]UIElement{other}, cx, cy) {
		t.Error("point check should pass for any clickable element")
	}
	if RecheckElement(save, []UIElement{other}, cx, cy) {
		t.Error("different element under point must fail identity recheck")
	}
	// Element gone entirely.
	if RecheckElement(save, nil, cx, cy) {
		t.Error("missing element must fail recheck")
	}
}

func TestForegroundElementsUnsupportedOffWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows enumerates for real")
	}
	if _, err := ForegroundElements(); !errors.Is(err, ErrUIAUnsupported) {
		t.Errorf("ForegroundElements err = %v, want ErrUIAUnsupported", err)
	}
}

func TestRecheckNamedRequiresTypeAndOverlap(t *testing.T) {
	save := UIElement{Name: "Save", ControlType: "Button", X: 100, Y: 50, W: 80, H: 32}
	// Same name, different control type: not the same control.
	menu := UIElement{Name: "Save", ControlType: "MenuItem", X: 100, Y: 50, W: 80, H: 32}
	if RecheckElement(save, []UIElement{menu}, 140, 66) {
		t.Error("named recheck must require same control type")
	}
	// Same name+type but moved away (no overlap): not itself.
	far := UIElement{Name: "Save", ControlType: "Button", X: 900, Y: 50, W: 80, H: 32}
	if RecheckElement(save, []UIElement{far}, 140, 66) {
		t.Error("named recheck must require overlapping bounds")
	}
	// Shifted but overlapping: passes and yields the fresh centre,
	// even though the stale point is now outside the fresh bounds.
	shifted := UIElement{Name: "Save", ControlType: "Button", X: 160, Y: 50, W: 80, H: 32}
	fresh, ok := RecheckElementFresh(save, []UIElement{shifted})
	if !ok {
		t.Fatal("shifted overlapping element must recheck")
	}
	if cx, cy := fresh.Center(); cx != 200 || cy != 66 {
		t.Errorf("fresh centre = (%d,%d), want (200,66)", cx, cy)
	}
	if MaxNumberedElements != 20 {
		t.Errorf("MaxNumberedElements = %d, want 20", MaxNumberedElements)
	}
}
