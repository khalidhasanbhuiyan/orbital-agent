package system

import (
	"errors"
	"strings"
	"testing"
	"time"
)

type fakePaste struct {
	clip     string
	focus    PasteFocus
	pasteErr error
	pasted   string
	waited   time.Duration
}

func (f *fakePaste) deps() PasteDeps {
	return PasteDeps{
		Focus:   func() PasteFocus { return f.focus },
		GetClip: func() string { return f.clip },
		SetClip: func(s string) error { f.clip = s; return nil },
		SendPaste: func() error {
			if f.pasteErr != nil {
				return f.pasteErr
			}
			f.pasted = f.clip
			return nil
		},
		Wait: func(d time.Duration) { f.waited = d },
	}
}

// Bangla mixed text with conjuncts (juktakkhor) pastes intact and
// the previous clipboard is restored, for Notepad/browser/Docs.
func TestV721BanglaPasteRestore(t *testing.T) {
	text := "আমি স্কুলে যাচ্ছি, ক্ষমা করবেন — hello বিশ্ব! স্ত্রী ও কৃষ্ণ"
	if !NeedsPasteTyping(text) {
		t.Fatal("Bangla text must use paste path")
	}
	for _, title := range []string{"Untitled - Notepad", "Google Docs - Chrome", "Document1 - Word", "TextEdit"} {
		f := &fakePaste{clip: "previous clipboard", focus: PasteFocus{App: title}}
		res := PasteTypeText(f.deps(), text)
		if !res.OK || f.pasted != text {
			t.Fatalf("%s: res=%+v pasted=%q", title, res, f.pasted)
		}
		if f.clip != "previous clipboard" {
			t.Fatalf("%s: clipboard not restored: %q", title, f.clip)
		}
		if f.waited < 400*time.Millisecond {
			t.Fatalf("%s: restore wait %v < 400ms", title, f.waited)
		}
		_ = ClassifyPasteTarget(title)
	}
	if ClassifyPasteTarget("Google Docs - Chrome") != "docs" ||
		ClassifyPasteTarget("Untitled - Notepad") != "notepad" ||
		ClassifyPasteTarget("x - Safari") != "browser" {
		t.Fatal("target classification wrong")
	}
}

// Password fields: never paste. Paste failure: clipboard restored.
func TestV721PasteSafety(t *testing.T) {
	f := &fakePaste{clip: "old", focus: PasteFocus{App: "Safari", IsPassword: true}}
	if res := PasteTypeText(f.deps(), "গোপন"); res.OK || f.pasted != "" || f.clip != "old" {
		t.Fatalf("password paste must refuse: %+v clip=%q", res, f.clip)
	}
	f2 := &fakePaste{clip: "old", focus: PasteFocus{App: "TextEdit"}, pasteErr: errors.New("blocked")}
	res := PasteTypeText(f2.deps(), "বাংলা")
	if res.OK || f2.clip != "old" || !strings.Contains(res.Message, "stage: paste") {
		t.Fatalf("paste failure must restore + name stage: %+v clip=%q", res, f2.clip)
	}
}

// Permission denied disables only that feature; grant->revoke follows.
func TestV721Permissions(t *testing.T) {
	st := EvaluatePermissions("darwin", false, true, true, true)
	if st.Features["control"] || !st.Features["live"] || !st.Features["chat"] || !st.Features["brain"] {
		t.Fatalf("denied accessibility must disable control only: %+v", st.Features)
	}
	st = EvaluatePermissions("darwin", true, true, true, true)
	if !st.Features["control"] {
		t.Fatal("grant must enable control")
	}
	st = EvaluatePermissions("darwin", true, false, false, true)
	if st.Features["live"] || st.Features["voice"] || !st.Features["control"] {
		t.Fatalf("revoke must disable live/voice only: %+v", st.Features)
	}
}

// Permission probes are cached: repeated checks must not re-probe
// (Apple Events probe can re-trigger the TCC prompt). Force re-probes.
func TestPermissionCheckCached(t *testing.T) {
	calls := 0
	old := permProber
	permProber = func() PermissionState { calls++; return EvaluatePermissions("darwin", true, true, true, true) }
	defer func() { permProber = old; permAt = permAt.Add(-permCacheTTL - 1) }()
	permAt = permAt.Add(-permCacheTTL - 1)
	_ = CheckPermissions()
	_ = CheckPermissions()
	_ = CheckPermissions()
	if calls != 1 {
		t.Fatalf("prober calls=%d want 1 (cached)", calls)
	}
	_ = CheckPermissionsForce()
	if calls != 2 {
		t.Fatalf("force calls=%d want 2", calls)
	}
}
