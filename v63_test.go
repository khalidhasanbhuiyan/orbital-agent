package main

import (
	"strings"
	"testing"

	"orbital-agent/internal/brain"
	"orbital-agent/internal/security"
)

// Brain v3: normal questions get normal answers, never clarify.
func TestV63Conversational(t *testing.T) {
	cases := []string{"hi", "hello", "kemon acho", "who are you", "tumi ke",
		"thanks", "dhonnobad", "bye", "ekta joke bolo", "mon kharap lagche",
		"good morning", "shubho ratri", "tumi ki ai", "tomar naam ki"}
	for _, in := range cases {
		steps, ask := brain.DefaultBrainPlan(in)
		if ask != "" && strings.Contains(ask, "clarify") {
			t.Errorf("%q: clarify instead of answer: %q", in, ask)
			continue
		}
		if len(steps) == 0 && ask == "" {
			t.Errorf("%q: no answer", in)
		}
		if len(steps) > 0 && steps[0].Action != "reply" {
			t.Errorf("%q: want reply step, got %+v", in, steps[0])
		}
	}
}

func TestV63GeneralKnowledge(t *testing.T) {
	_, ask := brain.DefaultBrainPlan("bangladesher rajdhani ki")
	if !strings.Contains(ask, "ঢাকা") {
		t.Errorf("capital BN: %q", ask)
	}
	_, ask = brain.DefaultBrainPlan("what is the capital of bangladesh")
	if !strings.Contains(ask, "Dhaka") {
		t.Errorf("capital EN: %q", ask)
	}
	_, ask = brain.DefaultBrainPlan("panir songket ki")
	if ask == "" || strings.Contains(ask, "clarify") {
		t.Errorf("water formula: %q", ask)
	}
}

// Deep Windows: exact page opens, not generic Settings.
func TestV63DeepWindows(t *testing.T) {
	cases := []struct{ in, wantSub string }{
		{"network adapter settings kholo", "ncpa.cpl"},
		{"device manager kholo", "DeviceManager"},
		{"programs and features kholo", "Microsoft.ProgramsAndFeatures"},
		{"network sharing center dekhao", "Microsoft.NetworkAndSharingCenter"},
		{"services kholo", "services.msc"},
		{"disk management kholo", "diskmgmt.msc"},
		{"event viewer kholo", "eventvwr.msc"},
		{"startup folder kholo", "shell:Startup"},
		{"remote desktop kholo", "remote"},
		{"credential manager kholo", "Microsoft.CredentialManager"},
	}
	for _, c := range cases {
		steps, ask := brain.DefaultBrainPlan(c.in)
		if len(steps) == 0 {
			t.Errorf("%q: no steps ask=%q", c.in, ask)
			continue
		}
		if steps[0].Action != "open" || !strings.Contains(steps[0].Target, c.wantSub) {
			t.Errorf("%q: got %s %q want target containing %q", c.in, steps[0].Action, steps[0].Target, c.wantSub)
		}
	}
	// Registry concept: guide, never silent execute.
	steps, ask := brain.DefaultBrainPlan("registry ki")
	if ask == "" && (len(steps) == 0 || steps[0].Action != "reply") {
		t.Errorf("registry concept must explain: steps=%+v ask=%q", steps, ask)
	}
	// Exact obedience unchanged.
	if steps, ask := brain.DefaultBrainPlan("device manager kholo na"); len(steps) != 0 || ask == "" {
		t.Errorf("negation must not act: %+v %q", steps, ask)
	}
	if steps, _ := brain.DefaultBrainPlan("pc shutdown koro"); len(steps) == 0 || !steps[0].RequiresApproval {
		t.Errorf("shutdown approval: %+v", steps)
	}
}

func TestV63DeepAllowlist(t *testing.T) {
	for _, target := range []string{
		"control.exe /name Microsoft.NetworkAndSharingCenter",
		"ncpa.cpl", "mstsc.exe",
		"ms-settings:network-ethernet",
	} {
		if tier, _ := security.Classify("open", target); tier != 1 {
			t.Errorf("open %q tier=%d want 1", target, tier)
		}
	}
	if tier, _ := security.Classify("open", "shell:Startup"); tier != 3 {
		t.Errorf("open shell:Startup tier=%d want 3 (persistence)", tier)
	}
	// v7.0 audit S2: admin consoles are no longer Tier 1.
	for _, target := range []string{"devmgmt.msc", "services.msc"} {
		if tier, _ := security.Classify("open", target); tier < 2 {
			t.Errorf("open %q tier=%d want >=2", target, tier)
		}
	}
	// Unknown exe with args stays approval-tier.
	if tier, _ := security.Classify("open", "evil.exe /run"); tier < 3 {
		t.Errorf("unknown exe tier=%d want 3", tier)
	}
	if tier, _ := security.Classify("open", "regedit.exe"); tier < 3 {
		t.Errorf("regedit tier=%d want 3", tier)
	}
}
