package brain

import "testing"

func TestThinkAskAmbiguous(t *testing.T) {
	if Think("eta koro").Ask == "" {
		t.Fatal("should ask")
	}
}
func TestThinkCapCutPlan(t *testing.T) {
	th := Think("capcut e video edit koro")
	if len(th.Plan) < 5 || th.Ask != "" {
		t.Fatalf("%+v", th)
	}
}
func TestThinkStepsPrepend(t *testing.T) {
	s, _ := ActionSteps("browser open kore first website er first video play koro")
	out := ThinkSteps("browser video play", s)
	if out[0].Label != "Thinking" {
		t.Fatal(out[0])
	}
}
