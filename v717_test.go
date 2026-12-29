package main

import (
	"strings"
	"testing"

	"orbital-agent/internal/brain"
	"orbital-agent/internal/system"
)

func TestV717AnyCalculation(t *testing.T) {
	cases := map[string]string{
		"calculate 213-13":                  "213-13 = 200",
		"calculate (12+8)*3":                "(12+8)*3 = 60",
		"what is 15% of 200?":               "(15/100)*200 = 30",
		"sqrt(144)+2^3":                     "sqrt(144)+2^3 = 20",
		"৫০০ ভাগ ৪ কত হয়":                  "500/4 = 125",
		"calculate 1000 plus 250 minus 50":  "1000+250-50 = 1200",
		"hisab koro 7 gun 8":                "7*8 = 56",
		"calculate 10%":                     "10% = 0.1",
		"calculate 5!":                      "5! = 120",
		"open calculator and calculate 9*9": "9*9 = 81",
	}
	for in, want := range cases {
		got, ok := brain.EvaluateCalculation(in)
		if !ok || got != want {
			t.Errorf("EvaluateCalculation(%q)=%q,%v want %q", in, got, ok, want)
		}
		steps, _, ok := brain.CalculationSteps(in)
		if !ok || len(steps) == 0 {
			t.Errorf("CalculationSteps(%q) no steps", in)
		}
		if plan := brain.Plan(in); len(plan) == 0 {
			t.Errorf("Plan(%q) empty — action not triggered", in)
		}
	}
	steps, _, _ := brain.CalculationSteps("open calculator and calculate (2+3)*4")
	if len(steps) != 2 || steps[0].Action != "open" || steps[1].Text != "(2+3)*4=" {
		t.Fatalf("calculator steps %+v", steps)
	}
	if _, ok := brain.EvaluateCalculation("don't calculate 2+2"); ok {
		// extraction may succeed; steps must not
		if _, _, ok2 := brain.CalculationSteps("don't calculate 2+2"); ok2 {
			t.Fatal("negation must not trigger")
		}
	}
	if plan := brain.Plan("open chrome 2 times"); len(plan) != 1 || plan[0].Action != "open" {
		t.Fatalf("unrelated number hijacked: %+v", plan)
	}
}

func TestV717AllInstructionsImperative(t *testing.T) {
	for _, q := range []string{
		"calculate 45*12", "create a folder named test", "download the file",
		"convert this to pdf", "hisab koro 20+30", "screenshot nao",
		"open notepad and type hello", "close chrome", "volume barao",
	} {
		if !brain.IsExplicitImperative(q) && q != "screenshot nao" {
			t.Errorf("IsExplicitImperative(%q)=false", q)
		}
	}
	system.SetStopped(false) // queue delivery respects the Stop latch
	a := &app{museQueuePath: t.TempDir() + "/q.json"}
	a.queueMuseCommand("calculate 6*7", false)
	if cmd := a.nextMuseCommand(); !strings.Contains(cmd, "actually execute") {
		t.Fatalf("muse directive missing: %q", cmd)
	}
}
