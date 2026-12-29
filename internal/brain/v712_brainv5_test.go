package brain

import "testing"

func TestV712BrainV5Package(t *testing.T) {
	m, err := LoadOrbitalBrain("../../../your_files/orbital-brain-v5.orbitalbrain")
	if err != nil {
		t.Fatal(err)
	}
	if m.neural == nil {
		t.Fatalf("neural dropped: %v", m.neuralErr)
	}
	if m.Threshold != 0.30 || m.Margin != 0.06 {
		t.Fatalf("gate %v/%v want 0.30/0.06", m.Threshold, m.Margin)
	}
	for in, want := range map[string]string{"open browser": "open_app", "browser kholo": "open_app", "close control panel": "close_app", "kemon acho": "greeting"} {
		got, conf, margin := m.Predict(in)
		t.Logf("%q -> %s %.3f/%.3f", in, got, conf, margin)
		if got != want {
			t.Errorf("%q=%s want %s", in, got, want)
		}
	}
	if steps, ask := m.PlanExact("open browser"); len(steps) == 0 || ask != "" {
		t.Fatalf("plan %v %q", steps, ask)
	}
	if steps, _ := m.PlanExact("do not open browser"); len(steps) != 0 {
		t.Fatalf("negation executed %v", steps)
	}
}
