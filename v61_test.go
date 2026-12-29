package main

import (
	"strings"
	"testing"
)

// v6.1: Muse queue + orbital_reply drain for UI.
func TestV61MuseReplyQueue(t *testing.T) {
	a, _ := testApp(t)
	a.queueMuseCommand("tumi ke?", false)
	if cmd := a.nextMuseCommand(); !strings.HasPrefix(cmd, "tumi ke?") {
		t.Fatalf("cmd %q", cmd)
	}
	a.pushMuseReply("Ami Orbital.", true, "")
	out := a.drainMuseReplies()
	if len(out) != 1 || out[0].Text != "Ami Orbital." || !out[0].Speak {
		t.Fatalf("replies %+v", out)
	}
	if len(a.drainMuseReplies()) != 0 {
		t.Fatal("drain must empty")
	}
}
