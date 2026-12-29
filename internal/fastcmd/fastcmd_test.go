package fastcmd

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func mustParse(t *testing.T, text string, want Cmd) {
	t.Helper()
	got, ok := Parse(text)
	if !ok {
		t.Errorf("Parse(%q) = not a fast command, want %+v", text, want)
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Parse(%q) = %+v, want %+v", text, got, want)
	}
}

func mustReject(t *testing.T, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if got, ok := Parse(text); ok {
			t.Errorf("Parse(%q) = %+v, want rejection", text, got)
		}
	}
}

func TestParseScroll(t *testing.T) {
	mustParse(t, "scroll down", Cmd{Kind: KindScroll, Arg: "down", Amount: 600})
	mustParse(t, "Scroll Up!", Cmd{Kind: KindScroll, Arg: "up", Amount: -600})
	mustParse(t, "scroll down 400", Cmd{Kind: KindScroll, Arg: "down", Amount: 400})
	mustParse(t, "scroll up 9999", Cmd{Kind: KindScroll, Arg: "up", Amount: -ScrollMax})
	mustParse(t, "scroll down a bit", Cmd{Kind: KindScroll, Arg: "down", Amount: 200})
	mustParse(t, "scroll up a little", Cmd{Kind: KindScroll, Arg: "up", Amount: -200})
	mustParse(t, "scroll down a little more", Cmd{Kind: KindScroll, Arg: "down", Amount: 200})
	mustParse(t, "scroll down more", Cmd{Kind: KindScroll, Arg: "down", Amount: 600})
	// Follow-up with no direction: caller supplies the last direction.
	mustParse(t, "a little more", Cmd{Kind: KindScrollMore, Amount: 200})
	mustParse(t, "a bit more", Cmd{Kind: KindScrollMore, Amount: 200})
	mustParse(t, "scroll a little more", Cmd{Kind: KindScrollMore, Amount: 200})
	// Roman Bangla.
	mustParse(t, "niche scroll koro", Cmd{Kind: KindScroll, Arg: "down", Amount: 600})
	mustParse(t, "upore scroll koro", Cmd{Kind: KindScroll, Arg: "up", Amount: -600})
	mustParse(t, "ektu niche scroll koro", Cmd{Kind: KindScroll, Arg: "down", Amount: 200})
	mustParse(t, "scroll down koro", Cmd{Kind: KindScroll, Arg: "down", Amount: 600})
	mustParse(t, "aro ektu scroll koro", Cmd{Kind: KindScrollMore, Amount: 200})
	// Prefixes / politeness.
	mustParse(t, "please scroll down", Cmd{Kind: KindScroll, Arg: "down", Amount: 600})
	mustParse(t, "scroll down please", Cmd{Kind: KindScroll, Arg: "down", Amount: 600})
	mustParse(t, "orbital, scroll down", Cmd{Kind: KindScroll, Arg: "down", Amount: 600})
	mustParse(t, "can you scroll down?", Cmd{Kind: KindScroll, Arg: "down", Amount: 600})
	mustParse(t, "could you please scroll up", Cmd{Kind: KindScroll, Arg: "up", Amount: -600})
}

func TestParseOpenFolder(t *testing.T) {
	for _, tc := range []struct{ in, arg string }{
		{"open downloads", "downloads"},
		{"open my downloads folder", "downloads"},
		{"open the documents folder", "documents"},
		{"open desktop", "desktop"},
		{"open home", "home"},
		{"open up downloads", "downloads"},
		{"downloads kholo", "downloads"},
		{"amar documents folder ta kholo", "documents"},
		{"desktop kholo", "desktop"},
		{"home kholo", "home"},
	} {
		mustParse(t, tc.in, Cmd{Kind: KindOpenFolder, Arg: tc.arg})
	}
	// Apps are Brain work, not fastcmd.
	mustReject(t, "open chrome", "open notepad", "open downloads and documents")
}

func TestParseTabsZoomClicksFormat(t *testing.T) {
	mustParse(t, "next tab", Cmd{Kind: KindNextTab})
	mustParse(t, "go to the next tab", Cmd{Kind: KindNextTab})
	mustParse(t, "porer tab e jao", Cmd{Kind: KindNextTab})
	mustParse(t, "previous tab", Cmd{Kind: KindPreviousTab})
	mustParse(t, "ager tab", Cmd{Kind: KindPreviousTab})
	mustParse(t, "zoom in", Cmd{Kind: KindZoomIn})
	mustParse(t, "zoom out koro", Cmd{Kind: KindZoomOut})
	mustParse(t, "zoom boro koro", Cmd{Kind: KindZoomIn})
	mustParse(t, "zoom choto koro", Cmd{Kind: KindZoomOut})
	mustParse(t, "double click", Cmd{Kind: KindDoubleClick})
	mustParse(t, "double-click koro", Cmd{Kind: KindDoubleClick})
	mustParse(t, "dui bar click koro", Cmd{Kind: KindDoubleClick})
	mustParse(t, "right click", Cmd{Kind: KindRightClick})
	mustParse(t, "bold the selection", Cmd{Kind: KindBold})
	mustParse(t, "bold koro", Cmd{Kind: KindBold})
	mustParse(t, "italicize selected text", Cmd{Kind: KindItalic})
	mustParse(t, "underline selection", Cmd{Kind: KindUnderline})
	mustParse(t, "screenshot", Cmd{Kind: KindScreenshot})
	mustParse(t, "take a screenshot", Cmd{Kind: KindScreenshot})
	mustParse(t, "screenshot nao", Cmd{Kind: KindScreenshot})
	mustParse(t, "show numbers", Cmd{Kind: KindShowNumbers})
	mustParse(t, "show the numbers", Cmd{Kind: KindShowNumbers})
	mustParse(t, "number gulo dekhao", Cmd{Kind: KindShowNumbers})
	mustParse(t, "hide numbers", Cmd{Kind: KindHideNumbers})
}

func TestParseLabelTypeExpect(t *testing.T) {
	mustParse(t, "label Hello", Cmd{Kind: KindLabel, Arg: "Hello"})
	mustParse(t, "label Meeting at 10:30", Cmd{Kind: KindLabel, Arg: "Meeting at 10:30"})
	mustParse(t, "type Hello, World!", Cmd{Kind: KindType, Arg: "Hello, World!"})
	mustParse(t, "type: keep  Case", Cmd{Kind: KindType, Arg: "keep  Case"})
	mustParse(t, "lekho ami aschi", Cmd{Kind: KindType, Arg: "ami aschi"})
	// Literal payloads are data: questions/negations inside are typed.
	mustParse(t, "type how are you?", Cmd{Kind: KindType, Arg: "how are you?"})
	mustParse(t, "type do not scroll", Cmd{Kind: KindType, Arg: "do not scroll"})
	mustParse(t, "label don't scroll", Cmd{Kind: KindLabel, Arg: "don't scroll"})
	mustParse(t, "expect Page 1", Cmd{Kind: KindExpect, Arg: "Page 1"})
	mustParse(t, "expect selected Page 1", Cmd{Kind: KindExpect, Arg: "selected Page 1"})
	mustParse(t, "expect unchecked Preview", Cmd{Kind: KindExpect, Arg: "unchecked Preview"})
	mustReject(t, "type", "type ", "label", "expect", "expect "+strings.Repeat("x", MaxExpectRunes+1))
}

func TestParseClickNumber(t *testing.T) {
	mustParse(t, "click 2", Cmd{Kind: KindClickNumber, Arg: "2", Amount: 2})
	mustParse(t, "click number 12", Cmd{Kind: KindClickNumber, Arg: "12", Amount: 12})
	mustParse(t, "click two", Cmd{Kind: KindClickNumber, Arg: "2", Amount: 2})
	mustParse(t, "click twenty", Cmd{Kind: KindClickNumber, Arg: "20", Amount: 20})
	mustParse(t, "dui number e click koro", Cmd{Kind: KindClickNumber, Arg: "2", Amount: 2})
	mustParse(t, "number 3 click koro", Cmd{Kind: KindClickNumber, Arg: "3", Amount: 3})
	// Named targets and malformed choices are never number picks.
	mustReject(t,
		"click the button", "click three dots", "click one of the results",
		"click 10:30", "click 100%", "click 0", "click 21", "click 49", "click -1",
		"click twenty one", "click forty-eight",
		"click next", "click", "click 2 now", "click fifty",
	)
}

func TestParsePress(t *testing.T) {
	mustParse(t, "press enter", Cmd{Kind: KindPress, Arg: "enter"})
	mustParse(t, "press ctrl+c", Cmd{Kind: KindPress, Arg: "ctrl+c"})
	mustParse(t, "press Control Shift T", Cmd{Kind: KindPress, Arg: "ctrl+shift+t"})
	mustParse(t, "press command+l", Cmd{Kind: KindPress, Arg: "primary+l"})
	mustParse(t, "press ctrl-c", Cmd{Kind: KindPress, Arg: "ctrl+c"})
	mustParse(t, "press page down", Cmd{Kind: KindPress, Arg: "pagedown"})
	mustParse(t, "press escape", Cmd{Kind: KindPress, Arg: "escape"})
	mustParse(t, "press f5", Cmd{Kind: KindPress, Arg: "f5"})
	mustParse(t, "press alt+tab", Cmd{Kind: KindPress, Arg: "alt+tab"})
	mustParse(t, "enter chap dao", Cmd{Kind: KindPress, Arg: "enter"})
	mustReject(t,
		"press", "press ctrl", "press banana", "press ctrl++c",
		"press ctrl+", "press next", "press prior", "press ctrl+ctrl+c",
		"press the red button",
	)
}

func TestParseWorkflows(t *testing.T) {
	mustParse(t, "save workflow find-text: press ctrl+f; type ferry tickets; press enter",
		Cmd{Kind: KindSaveWorkflow, Arg: "find-text",
			Steps: []string{"press ctrl+f", "type ferry tickets", "press enter"}})
	mustParse(t, "save workflow Find Text: scroll down; expect Page 1",
		Cmd{Kind: KindSaveWorkflow, Arg: "find-text",
			Steps: []string{"scroll down", "expect Page 1"}})
	// Plain-instruction steps (for the Brain) are allowed.
	mustParse(t, "save workflow morning: open chrome; scroll down",
		Cmd{Kind: KindSaveWorkflow, Arg: "morning",
			Steps: []string{"open chrome", "scroll down"}})
	mustParse(t, "run workflow find-text", Cmd{Kind: KindRunWorkflow, Arg: "find-text"})
	mustParse(t, "run workflow find text", Cmd{Kind: KindRunWorkflow, Arg: "find-text"})
	mustParse(t, "find-text workflow chalao", Cmd{Kind: KindRunWorkflow, Arg: "find-text"})
	mustParse(t, "list workflows", Cmd{Kind: KindListWorkflows})
	mustParse(t, "workflows dekhao", Cmd{Kind: KindListWorkflows})
	mustParse(t, "delete workflow find-text", Cmd{Kind: KindDeleteWorkflow, Arg: "find-text"})
	mustReject(t,
		"save workflow x",                   // no steps
		"save workflow x:",                  // empty steps
		"save workflow 9x: scroll down",     // name must start with a letter
		"save workflow x: scroll down;",     // empty step
		"save workflow x: don't scroll",     // negated step
		"save workflow x: how to scroll?",   // question step
		"save workflow x: run workflow y",   // no recursion
		"save workflow x: click 2",          // overlay numbers don't replay
		"save workflow x: press banana",     // malformed reserved command
		"run workflow",                      // no name
		"run workflow find-text with ferry", // input binding not folded into name
		"list workflow",                     // not the exact phrase
	)
}

// Gate safety: questions, negations and chat must never match.
func TestParseGateSafety(t *testing.T) {
	mustReject(t,
		// Negations (EN + roman Bangla).
		"don't scroll", "do not scroll down", "never scroll down",
		"don't open downloads", "scroll koro na", "scroll down korona",
		"niche scroll koro na", "downloads kholo na", "stop scrolling",
		"no, scroll down", "don't type hello", "never press enter",
		// Questions.
		"how to scroll?", "how do I scroll down", "what does scroll down do?",
		"scroll down?", "can you explain scrolling?", "why zoom in?",
		"kivabe scroll korbo", "scroll down kivabe", "ki scroll down korbo?",
		"is this the next tab?", "should I press enter?",
		// Chat / fragments / longer requests fall through to the Brain.
		"hello", "thank you", "scroll", "scroll down and open downloads",
		"scroll down then click the button", "I want to scroll down",
		"the page scrolls down by itself", "zoom", "tab",
		"open the downloads folder and delete old files",
		"make the text bold and bigger", "a little", "more",
		"", "   ", "orbital", "please",
	)
}

func TestValidateStep(t *testing.T) {
	for _, step := range []string{
		"scroll down", "press ctrl+f", "type hello", "expect Page 1",
		"open chrome", "click the save button", "find on page", "wait",
		"open downloads", "next tab",
	} {
		if !ValidateStep(step) {
			t.Errorf("ValidateStep(%q) = false, want true", step)
		}
	}
	for _, step := range []string{
		"", "don't scroll", "how to scroll?", "press banana", "click 99",
		"scroll sideways", "run workflow x", "save workflow x: scroll down",
		"click 2", "show numbers", "a little more", "type",
		strings.Repeat("word ", 200),
	} {
		if ValidateStep(step) {
			t.Errorf("ValidateStep(%q) = true, want false", step)
		}
	}
}

func TestNormalizeWorkflowName(t *testing.T) {
	for in, want := range map[string]string{
		"find-text": "find-text", "Find Text": "find-text",
		"my_workflow 2": "my-workflow-2", "  a  ": "a",
	} {
		got, ok := NormalizeWorkflowName(in)
		if !ok || got != want {
			t.Errorf("NormalizeWorkflowName(%q) = %q,%v want %q,true", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "9x", "-x-", "x!", strings.Repeat("a", 49)} {
		if _, ok := NormalizeWorkflowName(in); ok {
			t.Errorf("NormalizeWorkflowName(%q) accepted, want rejection", in)
		}
	}
}

func TestStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(filepath.Join(dir, "workflows"))

	// Empty store: list is empty, load/delete report not found.
	if names, err := store.Names(); err != nil || len(names) != 0 {
		t.Fatalf("Names on empty store = %v, %v", names, err)
	}
	if _, err := store.Load("missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Load missing err = %v, want ErrNotFound", err)
	}

	cmd, ok := Parse("save workflow Find Text: press ctrl+f; type ferry; press enter")
	if !ok {
		t.Fatal("save workflow did not parse")
	}
	if err := store.SaveCmd(cmd); err != nil {
		t.Fatalf("SaveCmd: %v", err)
	}
	if err := store.Save("other", []string{"scroll down", "open chrome"}); err != nil {
		t.Fatalf("Save other: %v", err)
	}

	// A name cannot be silently clobbered.
	if err := store.Save("find-text", []string{"scroll up"}); !errors.Is(err, ErrExists) {
		t.Fatalf("Save duplicate err = %v, want ErrExists", err)
	}
	// Invalid steps/names are rejected.
	if err := store.Save("bad", []string{"don't scroll"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Save negated step err = %v, want ErrInvalid", err)
	}
	if err := store.Save("9bad", []string{"scroll down"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Save bad name err = %v, want ErrInvalid", err)
	}
	if err := store.Save("empty", nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Save empty err = %v, want ErrInvalid", err)
	}

	// Persistence: a fresh Store over the same dir sees the same data.
	reopened := NewStore(filepath.Join(dir, "workflows"))
	wf, err := reopened.Load("Find Text")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if wf.Name != "find-text" ||
		!reflect.DeepEqual(wf.Steps, []string{"press ctrl+f", "type ferry", "press enter"}) {
		t.Fatalf("Load = %+v", wf)
	}
	names, err := reopened.Names()
	if err != nil || !reflect.DeepEqual(names, []string{"find-text", "other"}) {
		t.Fatalf("Names = %v, %v", names, err)
	}
	all, err := reopened.List()
	if err != nil || len(all) != 2 || all[0].UpdatedAt.IsZero() {
		t.Fatalf("List = %+v, %v", all, err)
	}

	// The file is owner-only.
	info, err := os.Stat(filepath.Join(dir, "workflows", "workflows.json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("workflows.json mode = %o, want 600", info.Mode().Perm())
	}

	// Delete, then the name can be reused.
	if err := reopened.Delete("find-text"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := reopened.Delete("find-text"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete again err = %v, want ErrNotFound", err)
	}
	if err := reopened.Save("find-text", []string{"scroll up"}); err != nil {
		t.Fatalf("Save after delete: %v", err)
	}
}

func TestStoreCorruptFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "workflows.json"),
		[]byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewStore(dir)
	if _, err := store.List(); err == nil {
		t.Fatal("List on corrupt file succeeded, want error")
	}
	// A corrupt file is never silently overwritten by Save.
	if err := store.Save("x", []string{"scroll down"}); err == nil {
		t.Fatal("Save over corrupt file succeeded, want error")
	}
	data, _ := os.ReadFile(filepath.Join(dir, "workflows.json"))
	if string(data) != "{not json" {
		t.Fatalf("corrupt file was overwritten: %q", data)
	}

	// A hand-edited file with an invalid step is rejected on load.
	if err := os.WriteFile(filepath.Join(dir, "workflows.json"),
		[]byte(`{"workflows":[{"name":"x","steps":["don't scroll"],`+
			`"updated_at":"2026-12-28T00:00:00Z"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.List(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("List with invalid step err = %v, want ErrInvalid", err)
	}
}
