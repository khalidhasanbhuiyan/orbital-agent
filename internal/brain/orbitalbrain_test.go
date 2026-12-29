package brain

import "testing"

func TestOrbitalBrainExact(t *testing.T) {
	m, err := LoadOrbitalBrain("../../../your_files/orbital-brain-v1.orbitalbrain")
	if err != nil {
		t.Skip("brain package not present:", err)
	}
	steps, ask := m.PlanExact("notepad kholo tarpor hello lekho")
	if ask != "" || len(steps) != 2 || steps[0].Target != "notepad" {
		t.Fatalf("steps=%+v ask=%q", steps, ask)
	}
	if _, ask := m.PlanExact("eta koro"); ask == "" {
		t.Fatal("ambiguous must ask")
	}
	if _, ask := m.PlanExact("notepad kholo na"); ask == "" {
		t.Fatal("negation must not act")
	}
	steps, _ = m.PlanExact("report.docx delete koro")
	if len(steps) != 1 || !steps[0].RequiresApproval {
		t.Fatalf("risky must need approval: %+v", steps)
	}
	if intent, _, _ := m.Predict("sound ta ektu bariye dao"); intent != "volume_up" {
		t.Fatal("banglish volume:", intent)
	}
}
