package security

import (
	"testing"
	"time"
)

func TestApprovalOutcomeDoubleDecide(t *testing.T) {
	a := NewApprovals()
	ran := 0
	id := a.Create("x", 3, func() (string, error) { ran++; return "done", nil })
	if oc := a.DecideOutcome(id, true); oc.Outcome != "executed" || ran != 1 {
		t.Fatalf("executed %+v ran=%d", oc, ran)
	}
	if oc := a.DecideOutcome(id, true); oc.Outcome != "not_found" || ran != 1 {
		t.Fatalf("double decide %+v ran=%d", oc, ran)
	}
	id2 := a.Create("y", 3, func() (string, error) { return "", nil })
	if oc := a.DecideOutcome(id2, false); oc.Outcome != "denied" {
		t.Fatal("denied distinct")
	}
}

func TestSessionTTLAndHotkeyPlus(t *testing.T) {
	s := NewSessions()
	tok, _, ok := s.Exchange(s.NewLoginCode())
	if !ok || !s.Valid(tok) {
		t.Fatal("session valid")
	}
	s.mu.Lock()
	s.sessions[tok].created = time.Now().Add(-13 * time.Hour)
	s.mu.Unlock()
	if s.Valid(tok) {
		t.Fatal("expired session must die")
	}
	if _, canon, err := ParseHotkey("ctrl+plus"); err != nil || canon != "ctrl+plus" {
		t.Fatalf("ctrl+plus %s %v", canon, err)
	}
	if _, _, err := ParseHotkey("ctrl+minus"); err != nil {
		t.Fatal("ctrl+minus")
	}
}
