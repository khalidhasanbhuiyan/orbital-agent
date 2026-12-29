package learning

import (
	"strings"
	"testing"
)

func TestRedactDropsSensitiveAndStripsIdentifiers(t *testing.T) {
	for _, s := range []string{
		"my password is hunter2", "pay 500 taka bkash",
		"otp code ta dao", "api key save koro",
	} {
		if Redact(s) != "" {
			t.Fatalf("sensitive must drop whole: %q -> %q", s, Redact(s))
		}
	}
	out := Redact(`open C:\Users\rony\secret.txt and mail rony@example.com token orb_abc123 call 01712345678 "private note" https://example.com/x`)
	for _, leak := range []string{"rony", "example.com", "orb_abc123", "01712345678", "private note", "secret.txt"} {
		if strings.Contains(out, leak) {
			t.Fatalf("redaction leaked %q in %q", leak, out)
		}
	}
	if Redact("open chrome") != "open chrome" {
		t.Fatal("safe instruction must pass through")
	}
}

func TestShareQueueEnqueueDeleteClearDrain(t *testing.T) {
	s := NewShare(t.TempDir())
	if !s.Enqueue("open chrome", "orbital", "open", "done", "") {
		t.Fatal("safe enqueue refused")
	}
	if s.Enqueue("password dao", "orbital", "reply", "reply", "") {
		t.Fatal("sensitive enqueue accepted")
	}
	entries := s.List()
	if len(entries) != 1 {
		t.Fatalf("queue len %d", len(entries))
	}
	if !s.Delete(entries[0].ID) || len(s.List()) != 0 {
		t.Fatal("delete failed")
	}
	s.Enqueue("open notepad", "orbital", "open", "failed", "")
	s.Enqueue("volume baraw", "orbital", "correction", "correction", "volume komaw")
	if got := s.Drain(); len(got) != 2 || len(s.List()) != 0 {
		t.Fatalf("drain %v", got)
	}
	s.Enqueue("open calc", "orbital", "open", "done", "")
	s.Clear()
	if len(s.List()) != 0 {
		t.Fatal("clear failed")
	}
}

func TestSensitiveBroadened(t *testing.T) {
	for _, s := range []string{
		"my passwd is hunter2", "pwd ta dao", "code 1 2 3 4 5 6",
		"otp 1234-5678", "number 123456", "password dao",
	} {
		if !Sensitive(s) {
			t.Errorf("Sensitive(%q) = false, want true", s)
		}
		if Redact(s) != "" {
			t.Errorf("Redact(%q) must drop sensitive text", s)
		}
	}
	for _, s := range []string{"open chrome", "scroll down 3 times", "volume 50 koro"} {
		if Sensitive(s) {
			t.Errorf("Sensitive(%q) = true, want false", s)
		}
	}
}

func TestRecordRedactsBeforeStore(t *testing.T) {
	s := New(t.TempDir())
	if !s.Record(`open file C:\Users\rony\notes.txt`, "open", "done", "") {
		t.Fatal("safe command must record")
	}
	entries := s.List()
	if len(entries) != 1 || entries[0].Command != "open file [path]" {
		t.Fatalf("stored command not redacted: %+v", entries)
	}
	if s.Record("my passwd is hunter2", "type", "done", "") {
		t.Fatal("sensitive command must not record")
	}
	if s.Record("open chrome", "correction", "correction", "code 1 2 3 4 5 6") {
		t.Fatal("sensitive correction must not record")
	}
	if len(s.List()) != 1 {
		t.Fatalf("entries = %d, want 1", len(s.List()))
	}
}
