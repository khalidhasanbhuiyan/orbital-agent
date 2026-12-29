package main

// Gate-ensemble eval harness (2026-12-27): replays held-out inputs +
// raw Brain v6 outputs through the exact decision logic of
// orbitalBrainV6Reply (brain_v6.go), using the real parse/map/gate
// functions, stopping before ContinuePlan execution. Step approval
// classification uses security.Classify/NeedsApprovalFor exactly as
// executePlan does (ExplicitUserCommand=false for model plans).
// V5 gate: embedded fallback (no installed package in this env).

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"orbital-agent/internal/brain"
	"orbital-agent/internal/security"
)

type gateCase struct {
	Cat     string `json:"cat"`
	Mode    string `json:"mode"`
	History []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"history"`
	User     string `json:"user"`
	Expected string `json:"expected"`
	Raw      string `json:"raw"`
}

type gateResult struct {
	Cat        string   `json:"cat"`
	Mode       string   `json:"mode"`
	User       string   `json:"user"`
	Raw        string   `json:"raw"`
	Outcome    string   `json:"outcome"` // chat|ask_clarify|ask_approval|execute|answer|fail_trigger
	OutcomeOff string   `json:"outcome_safe_off"`
	BlockedBy  string   `json:"blocked_by,omitempty"`
	Steps      []string `json:"steps,omitempty"`
	V5Intent   string   `json:"v5_intent,omitempty"`
	V5Conf     float64  `json:"v5_conf,omitempty"`
	V5Margin   float64  `json:"v5_margin,omitempty"`
	PlanMode   string   `json:"plan_mode,omitempty"`
	PlanConf   float64  `json:"plan_conf,omitempty"`
	Explicit   bool     `json:"explicit"`
	Negated    bool     `json:"negated"`
	Question   bool     `json:"question"`
}

func evalGate(c gateCase, safeMode bool) gateResult {
	text := c.User
	raw := c.Raw
	res := gateResult{Cat: c.Cat, Mode: c.Mode, User: text, Raw: raw}
	plan, isJSON := parseBrainV6Plan(raw)
	res.PlanMode, res.PlanConf = plan.Mode, plan.Confidence
	negated := brain.NegatedActionCommand(text)
	question := brain.IsQuestionForm(text) && !brain.IsExplicitImperative(text)
	explicit := brain.IsExplicitImperative(text) && !negated
	res.Negated, res.Question, res.Explicit = negated, question, explicit
	mode := strings.ToLower(strings.TrimSpace(plan.Mode))
	if !isJSON {
		mode = "chat"
	}
	wantExec := isJSON && (mode == "command" || mode == "mixed" ||
		mode == "confirm" || (mode == "" && len(plan.Steps) > 0))
	if isBareConfirm(text) && len(c.History) == 0 {
		res.Outcome, res.BlockedBy = "ask_clarify", "bare_confirm_no_history"
		return res
	}
	steps := mapBrainV6Steps(plan)
	if wantExec && len(steps) > 0 && !explicit && !negated && !question {
		if intent, conf, margin, thr, marginMin, _, gateOK := brain.V5GateFrom("", text); gateOK {
			res.V5Intent, res.V5Conf, res.V5Margin = intent, conf, margin
			if brain.ChattyV5Intent(intent) && conf >= thr && margin >= marginMin {
				res.Outcome, res.BlockedBy = "ask_clarify", "v5_gate"
				return res
			}
		}
	}
	if negated || question || mode == "chat" || !wantExec {
		if !(explicit && !negated && !question) {
			res.Outcome = "chat"
			switch {
			case negated && wantExec && len(steps) > 0:
				res.BlockedBy = "negation_rule"
			case question && wantExec && len(steps) > 0:
				res.BlockedBy = "question_rule"
			case mode == "chat" && len(steps) > 0:
				res.BlockedBy = "mode_chat_steps_dropped"
			}
			return res
		}
		steps = nil
		res.BlockedBy = "model_chat_deterministic_hands"
	}
	if len(steps) == 0 && (explicit || wantExec) {
		if fs, _ := deterministicFallback(text, plan); len(fs) > 0 {
			steps = fs
			res.BlockedBy = "deterministic_fallback"
		}
	}
	if len(steps) == 0 {
		switch {
		case wantExec && planAsksUser(plan):
			res.Outcome, res.BlockedBy = "ask_clarify", "ask_user_preserved"
		case explicit || wantExec:
			res.Outcome, res.BlockedBy = "fail_trigger", "no_executable_steps"
		default:
			res.Outcome = "chat"
		}
		return res
	}
	if brain.HardFloorUserText(text) {
		res.Outcome, res.BlockedBy = "ask_approval", "hard_floor_user_text"
		for _, st := range steps {
			res.Steps = append(res.Steps, st.Action+" "+st.Target+" "+st.Text)
		}
		return res
	}
	// executePlan approval classification, in order, no execution.
	for _, st := range steps {
		res.Steps = append(res.Steps, st.Action+" "+st.Target+" "+st.Text)
		if st.Action == "reply" {
			if st.RequiresApproval {
				res.Outcome = "ask_approval"
				return res
			}
			continue
		}
		if brain.ValidateStep(st) != nil {
			continue
		}
		target := st.Text
		if target == "" {
			target = st.Target
		}
		tier, _ := security.Classify(st.Action, target)
		if security.NeedsApprovalFor(st.Action, target, tier, st.RequiresApproval, safeMode) {
			res.Outcome = "ask_approval"
			res.BlockedBy = fmt.Sprintf("tier%d_approval:%s", tier, st.Action)
			return res
		}
		res.Outcome = "execute"
		return res
	}
	res.Outcome = "answer" // only reply steps
	return res
}

func TestGateEvalReplay(t *testing.T) {
	f, err := os.Open("/tmp/v6_gate_cases.jsonl")
	if err != nil {
		t.Skip("no cases file")
	}
	defer f.Close()
	out, _ := os.Create("/tmp/v6_gate_results.jsonl")
	defer out.Close()
	enc := json.NewEncoder(out)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	n := 0
	for sc.Scan() {
		var c gateCase
		if json.Unmarshal(sc.Bytes(), &c) != nil {
			continue
		}
		r := evalGate(c, true)
		r.OutcomeOff = evalGate(c, false).Outcome
		enc.Encode(r)
		n++
	}
	fmt.Println("gate eval cases:", n)
}
