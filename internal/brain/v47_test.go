package brain

import (
	"strings"
	"testing"
)

// regression: Brain clarify must not block connected AI provider.
func TestV47ClarifyGoesToRemote(t *testing.T) {
	e := New()
	called := false
	resp := e.Process("who are you?", ProcessOptions{
		BrainPlan: func(string) ([]PlanStep, string) {
			return nil, "ঠিক বুঝিনি — Please clarify exactly what to do."
		},
		RemoteChat: func(sys, user string) RemoteResult {
			called = true
			if user != "who are you?" {
				t.Fatalf("remote got %q", user)
			}
			return RemoteResult{Reply: "I am Orbital.", Provider: "OpenRouter",
				Model: "openrouter/auto", Attempted: true}
		},
	})
	if !called || resp.Reply != "I am Orbital." || resp.Provider != "OpenRouter" {
		t.Fatalf("resp %+v called=%v", resp, called)
	}
}

// local intent executes locally, remote never asked.
func TestV47LocalIntentNotRemote(t *testing.T) {
	e := New()
	resp := e.Process("volume up", ProcessOptions{
		BrainPlan: func(string) ([]PlanStep, string) {
			return []PlanStep{{Action: "media", Label: "Volume up", LabelBN: "শব্দ বাড়ানো", Target: "volume_up"}}, ""
		},
		RemoteChat: func(sys, user string) RemoteResult {
			t.Fatal("remote must not be asked for local intent")
			return RemoteResult{}
		},
	})
	if len(resp.Steps) != 1 {
		t.Fatalf("steps %+v", resp)
	}
}

// provider failure shown in Bangla, not clarify.
func TestV47RemoteErrorBangla(t *testing.T) {
	e := New()
	resp := e.Process("tell me a story", ProcessOptions{
		BrainPlan: func(string) ([]PlanStep, string) { return nil, "Please clarify" },
		RemoteChat: func(sys, user string) RemoteResult {
			return RemoteResult{Provider: "OpenRouter", Attempted: true,
				ErrBN: "OpenRouter-এ ক্রেডিট শেষ — ক্রেডিট যোগ করুন।"}
		},
	})
	if !strings.Contains(resp.Reply, "ক্রেডিট") {
		t.Fatalf("reply %q", resp.Reply)
	}
}

// no provider -> clarify preserved.
func TestV47NoRemoteClarify(t *testing.T) {
	e := New()
	resp := e.Process("eta koro", ProcessOptions{
		BrainPlan:  func(string) ([]PlanStep, string) { return nil, "Please clarify exactly" },
		RemoteChat: func(sys, user string) RemoteResult { return RemoteResult{} },
	})
	if resp.Reply != "Please clarify exactly" {
		t.Fatalf("reply %q", resp.Reply)
	}
}
