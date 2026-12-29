package brain

import "testing"

func TestV719VisionFirstVideo(t *testing.T) {
	steps, ok := ActionSteps("browser open kore first website er first video play koro")
	if !ok || len(steps) < 6 {
		t.Fatalf("vision steps=%v ok=%v", steps, ok)
	}
	found := false
	for _, s := range steps {
		if s.Action == "click_at" {
			found = true
		}
		if ValidateStep(s) != nil && s.Action != "reply" {
			t.Fatalf("invalid %v", s)
		}
	}
	if !found {
		t.Fatal("no click_at")
	}
}
func TestV719CapCut(t *testing.T) {
	steps, ok := ActionSteps("CapCut open kore amar raw video properly edit koro")
	if !ok || steps[0].Target != "capcut" {
		t.Fatalf("capcut %v %v", steps, ok)
	}
}
func TestV719NegationQuestion(t *testing.T) {
	if _, ok := ActionSteps("browser e first video play koro na"); ok {
		t.Fatal("negation acted")
	}
}
