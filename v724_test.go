package main

import (
	"testing"

	"orbital-agent/internal/config"
	"orbital-agent/internal/fastcmd"
)

func TestV724FastPath(t *testing.T) {
	if config.Version != "7.28.17" {
		t.Fatalf("version %q, want 7.28.12", config.Version)
	}
	if _, ok := fastcmd.Parse("show numbers"); !ok {
		t.Fatal("show numbers must parse")
	}
	if _, ok := fastcmd.Parse("don't scroll down"); ok {
		t.Fatal("negation must not parse")
	}
	a := &app{}
	cfg := config.Config{Language: "en", GuideMode: true}
	resp, handled := a.tryFastCommand("scroll down", cfg)
	if !handled || resp.Engine != "orbital-fast" {
		t.Fatalf("guide fast path not handled: %+v", resp)
	}
	if _, handled := a.tryFastCommand("how to scroll down?", cfg); handled {
		t.Fatal("question must fall through to brain")
	}
}
