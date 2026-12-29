package brain

import "strings"

// v7.20 self-thinking: plan -> reason -> act -> check -> retry -> ask.
// Deterministic local thinking layer for every brain: before acting it
// decomposes the goal, estimates confidence, and asks instead of
// guessing when confused. executePlan retries a failed step once
// after a wait+screenshot check, then asks the user if still stuck.

type Thought struct {
	Goal       string
	Plan       []string
	Confidence float64 // 0..1
	Ask        string  // non-empty: confused, ask user, do not act
}

// Think reasons about a command before any action.
func Think(text string) Thought {
	low := strings.ToLower(strings.TrimSpace(text))
	t := Thought{Goal: text, Confidence: 0.9}
	// Ambiguous reference with no target: confused -> ask.
	ambig := []string{"eta koro", "seta koro", "do it", "do that", "oitai", "sheta", "সেটা করো", "এটা করো", "ওটা"}
	hasTarget := containsAny(low, "capcut", "browser", "chrome", "notepad", "video", "file", "app", "settings", "calculator", "youtube", "website")
	for _, a := range ambig {
		if strings.Contains(low, a) && !hasTarget && len(strings.Fields(low)) <= 4 {
			t.Confidence = 0.3
			t.Ask = "Bujhlam na thik ki korte bolcho — konta, kothay? Ektu clear kore bolo, tahole nije plan kore korbo. / I am not sure what you mean — tell me exactly what and where, then I will plan and do it."
			return t
		}
	}
	if containsAny(low, "capcut", "ক্যাপকাট") {
		t.Plan = []string{"open CapCut", "see screen", "edit plan: trim bad footage, hook, beat cuts, captions, music, color", "act step by step", "screenshot check each step", "retry once if a step fails", "ask you if stuck"}
	} else if containsAny(low, "browser", "website", "video", "youtube") {
		t.Plan = []string{"open browser", "wait load", "see screen", "click target", "screenshot check", "retry once if not playing/open", "ask you if stuck"}
	} else {
		t.Plan = []string{"understand goal", "act", "check result", "retry once if failed", "ask you if confused"}
	}
	return t
}

// ThinkSteps prepends a short thinking reply to a plan so the user
// sees Orbital reason before acting (multi-step plans only).
func ThinkSteps(text string, steps []PlanStep) []PlanStep {
	if len(steps) < 3 {
		return steps
	}
	th := Think(text)
	if th.Ask != "" {
		return []PlanStep{{Action: "reply", Text: th.Ask, Label: "Ask", LabelBN: "Ask", Status: "pending"}}
	}
	msg := "Think: goal bujhlam. Plan: " + strings.Join(th.Plan, " -> ") + ". Check kore kore korbo, atke gele jiggesh korbo."
	return append([]PlanStep{{Action: "reply", Text: msg, Label: "Thinking", LabelBN: "Thinking", Status: "pending"}}, steps...)
}
