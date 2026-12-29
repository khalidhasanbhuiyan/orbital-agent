package main

import (
	"testing"

	"orbital-agent/internal/brain"
)

func TestV716CalculatorSteps(t *testing.T) {
	steps, result, ok := brain.CalculationSteps("open calculator and calculate 213-13")
	if !ok || len(steps) != 2 || steps[0].Action != "open" || steps[1].Text != "213-13=" || result != "213-13 = 200" {
		t.Fatalf("steps=%v result=%q ok=%v", steps, result, ok)
	}
}
func TestV716ProsePlanNoSteps(t *testing.T) {
	if _, ok := parseProviderPlan("I will open the calculator and perform the calculation 213 - 13 for you."); ok {
		t.Fatal("prose must not parse as plan")
	}
	plan, ok := parseProviderPlan("```json\n{\"reply\":\"ok\",\"steps\":[{\"action\":\"open_app\",\"app\":\"calculator\"},{\"action\":\"type_text\",\"value\":\"213-13=\"}]}\n```")
	if !ok {
		t.Fatal("json plan")
	}
	steps := stepsFromPlan(plan, "open calculator and calculate 213-13")
	if len(steps) != 2 || steps[0].Action != "open" || steps[1].Action != "type" || steps[1].Text != "213-13=" {
		t.Fatalf("steps=%v", steps)
	}
}
