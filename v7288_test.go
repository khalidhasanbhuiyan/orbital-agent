package main

import (
	"os"
	"strings"
	"testing"

	"orbital-agent/internal/config"
)

func TestV7288ApprovalLeavesImmediatelyNoFlickerFocus(t *testing.T) {
	if config.Version != "7.28.17" {
		t.Fatalf("version %q", config.Version)
	}
	b, err := os.ReadFile("internal/web/static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	hide := strings.Index(s, "card leaves IMMEDIATELY")
	api := strings.Index(s[hide:], `api("/api/approve"`)
	if hide < 0 || api < 0 {
		t.Fatal("optimistic approval hide missing")
	}
	// hide happens before backend call in decide flow
	seg := s[hide : hide+api]
	if !strings.Contains(seg, `approvalCard").classList.add("hidden")`) {
		t.Fatal("card not hidden before approve api")
	}
	if strings.Contains(s, "workingRestoreBig = true") {
		t.Fatal("working shrink flicker still present")
	}
	if !strings.Contains(s, "function focusComposer()") {
		t.Fatal("focus restore missing")
	}
}
