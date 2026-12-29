package wake

import (
	"testing"
	"time"
)

func TestWakeStateMachine(t *testing.T) {
	m := New()
	if m.State() != NeedsConsent {
		t.Fatal("default needs consent")
	}
	if m.Enable(false) != NeedsConsent || m.Check("orbital", 0.9) {
		t.Fatal("no consent, no wake")
	}
	if m.Enable(true) != Listening {
		t.Fatal("consent enables listening")
	}
	if m.Check("orbitals are cool", 0.9) {
		t.Fatal("substring false positive")
	}
	if m.Check("orbital", 0.3) {
		t.Fatal("low confidence must not trigger")
	}
	if !m.Check("Orbital!", 0.9) {
		t.Fatal("clear orbital triggers")
	}
	if m.State() != Cooldown || m.Check("orbital", 0.9) {
		t.Fatal("cooldown blocks retrigger")
	}
	m.lastTrig = time.Now().Add(-10 * time.Second)
	m.Pause("battery")
	if m.State() != Paused || m.Check("অরবিটাল", 0.9) {
		t.Fatal("paused blocks")
	}
	m.Resume()
	if !m.Check("অরবিটাল", 0.9) {
		t.Fatal("bangla wake triggers")
	}
	m.Disable()
	if m.Check("orbital", 0.9) {
		t.Fatal("disabled blocks")
	}
	if l, s := DutyCycle(true); l >= s {
		t.Fatal("battery saver duty cycle must sleep longer")
	}
}

func TestExtractCommand(t *testing.T) {
	if got := ExtractCommand("Orbital, notepad kholo"); got != "notepad kholo" {
		t.Fatalf("command carryover: %q", got)
	}
	if got := ExtractCommand("অরবিটাল সাউন্ড বাড়াও"); got != "সাউন্ড বাড়াও" {
		t.Fatalf("bangla command: %q", got)
	}
	if got := ExtractCommand("Orbital"); got != "" {
		t.Fatalf("name only: %q", got)
	}
	if got := ExtractCommand("open notepad"); got != "" {
		t.Fatalf("no wake word: %q", got)
	}
}

func TestWakeVariantsV63(t *testing.T) {
	for _, s := range []string{"Hey Orbital", "hi orbital!", "অরবিটাল শোনো"} {
		if !IsWakePhrase(s, 0.9) {
			t.Errorf("wake variant %q", s)
		}
	}
	if got := ExtractCommand("Orbital shuno notepad kholo"); got != "notepad kholo" {
		t.Errorf("filler strip: %q", got)
	}
	if IsWakePhrase("orbital mechanics lecture", 0.4) {
		t.Error("low confidence false positive")
	}
	// Normal speech energy (JS: 0.65+maxRms*3, maxRms ~0.02) must pass;
	// near-silence energy must not.
	if !IsWakePhrase("orbital", 0.71) || !IsWakePhrase("অরবিটাল", 0.65) {
		t.Error("normal-speech wake rejected by fake RMS confidence")
	}
	if IsWakePhrase("orbital", 0.5) {
		t.Error("near-silence wake must not trigger")
	}
	// Strict v6.3: mishear variants + TV/background never trigger.
	for _, s := range []string{"orbitale", "orbidal", "the orbital station is now visible in the sky tonight", "and then he said orbital was great"} {
		if IsWakePhrase(s, 0.95) {
			t.Errorf("false wake %q", s)
		}
	}
}
