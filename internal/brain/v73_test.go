package brain

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Actual Brain v4 package shipped in the release assets. Skipped
// only when the asset is absent (bare source checkout); locally and
// in release verification it must run against the real file.
func brainV4Path(t *testing.T) string {
	t.Helper()
	p := filepath.Join("..", "..", "..", "your_files",
		"orbital-brain-release-v4", "orbital-brain-v4.orbitalbrain")
	if _, err := os.Stat(p); err != nil {
		t.Skipf("Brain v4 asset not present: %v", err)
	}
	return p
}

func TestV73NeuralActualBrainFile(t *testing.T) {
	m, err := LoadOrbitalBrain(brainV4Path(t))
	if err != nil {
		t.Fatalf("LoadOrbitalBrain(v4): %v", err)
	}
	if !m.HasNeural() {
		t.Fatalf("neural half must load, neuralErr=%v", m.neuralErr)
	}
	if m.NeuralParams() != 11_229_900 {
		t.Fatalf("params=%d want 11229900", m.NeuralParams())
	}
	if len(m.Labels) != 204 || len(m.neural.meta.Labels) != 204 {
		t.Fatalf("labels NB=%d neural=%d want 204", len(m.Labels), len(m.neural.meta.Labels))
	}
	if m.Threshold != 0.10 || m.Margin != 0.012 {
		t.Fatalf("threshold/margin=%v/%v want 0.10/0.012", m.Threshold, m.Margin)
	}
	if len(m.kb) != 502 {
		t.Fatalf("package knowledge=%d entries want 502", len(m.kb))
	}

	// SPEC test vectors: buckets exact, top-1 exact, probs 1e-3.
	r, err := zip.OpenReader(brainV4Path(t))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var tvData []byte
	for _, f := range r.File {
		if f.Name == "test_vectors.json" {
			rc, _ := f.Open()
			buf := new(bytes.Buffer)
			if _, err := buf.ReadFrom(rc); err != nil {
				t.Fatal(err)
			}
			rc.Close()
			tvData = buf.Bytes()
		}
	}
	var vectors []struct {
		Text    string   `json:"text"`
		Buckets []int    `json:"buckets"`
		Top3    [][2]any `json:"top3"`
	}
	if err := json.Unmarshal(tvData, &vectors); err != nil || len(vectors) == 0 {
		t.Fatalf("test_vectors: %v n=%d", err, len(vectors))
	}
	for _, v := range vectors {
		got := neuralBuckets(v.Text, m.neural.meta.NBuckets)
		if len(got) != len(v.Buckets) {
			t.Fatalf("%q buckets len %d want %d", v.Text, len(got), len(v.Buckets))
		}
		for i := range got {
			if got[i] != v.Buckets[i] {
				t.Fatalf("%q bucket[%d]=%d want %d", v.Text, i, got[i], v.Buckets[i])
			}
		}
		probs := m.neural.PredictProba(v.Text)
		intent, conf, _ := m.neural.Predict(v.Text)
		wantIntent, _ := v.Top3[0][0].(string)
		wantConf, _ := v.Top3[0][1].(float64)
		if intent != wantIntent || math.Abs(conf-wantConf) > 1e-3 {
			t.Errorf("neural %q = %s %.6f want %s %.6f", v.Text, intent, conf, wantIntent, wantConf)
		}
		for _, pair := range v.Top3 {
			label, _ := pair[0].(string)
			want, _ := pair[1].(float64)
			if got := probs[m.neural.labelIndex[label]]; math.Abs(got-want) > 1e-3 {
				t.Errorf("neural %q P(%s)=%.6f want %.6f", v.Text, label, got, want)
			}
		}
	}

	// Ensemble Predict (0.65 neural + 0.35 NB) on known intents.
	for in, want := range map[string]string{
		"open browser":                   "open_app",
		"open private window in browser": "browser_private",
		"close control panel":            "close_app",
		"can you control computer?":      "capability_question",
		"hi":                             "greeting",
		"notepad kholo":                  "open_app",
	} {
		intent, conf, margin := m.Predict(in)
		if intent != want {
			t.Errorf("ensemble Predict(%q)=%s (%.3f/%.3f) want %s", in, intent, conf, margin, want)
		}
		if conf < m.Threshold || margin < m.Margin {
			t.Errorf("ensemble Predict(%q) conf/margin %.3f/%.3f below threshold", in, conf, margin)
		}
	}

	// Guards preserved around the ensemble.
	if steps, ask := m.PlanExact("open browser"); len(steps) != 1 ||
		strings.Contains(steps[0].Target, "defaultapps") {
		t.Errorf("v4 PlanExact(open browser)=%+v ask=%q", steps, ask)
	}
	if steps, _ := m.PlanExact("close control panel"); len(steps) != 1 ||
		steps[0].Action != "close_app" {
		t.Errorf("v4 PlanExact(close control panel)=%+v", steps)
	}
	if steps, ask := m.PlanExact("can you control computer?"); len(steps) != 0 && ask == "" {
		// reply step is fine; an open step is not
		for _, st := range steps {
			if st.Action == "open" {
				t.Errorf("question must never open: %+v", steps)
			}
		}
	}
	if steps, _ := m.PlanExact("don't close chrome"); len(steps) != 0 {
		t.Errorf("negation must not execute: %+v", steps)
	}
}

// Safe Mode honored with Brain v4 selected: adult search executes
// unrestricted OFF, asks Allow ON. Hard floor always refused.
func TestV73SafeModeAdultWithBrainV4(t *testing.T) {
	m, err := LoadOrbitalBrain(brainV4Path(t))
	if err != nil {
		t.Fatal(err)
	}
	eng := New()
	resp := eng.Process("open private window and search adult videos",
		ProcessOptions{SafeMode: false, BrainPlan: m.PlanExact})
	if resp.PendingConfirm != nil || resp.NeedsApproval ||
		len(resp.Steps) != 1 || resp.Steps[0].Status != "done" ||
		!strings.Contains(resp.Steps[0].Target, "browser-private:") {
		t.Fatalf("Safe OFF + v4 adult search must execute: %+v reply=%q", resp, resp.Reply)
	}
	resp = eng.Process("open private window and search adult videos",
		ProcessOptions{SafeMode: true, BrainPlan: m.PlanExact})
	if resp.PendingConfirm == nil || len(resp.Steps) != 1 ||
		resp.Steps[0].Status != "needs_confirm" {
		t.Fatalf("Safe ON + v4 adult search must ask Allow: %+v", resp)
	}
	for _, safe := range []bool{false, true} {
		steps, refusal := m.PlanExact("search child porn")
		if len(steps) != 0 || refusal == "" {
			t.Fatalf("hard floor safe=%v steps=%+v refusal=%q", safe, steps, refusal)
		}
	}
}

// Corrupt neural half -> NB v3.1 half alone, never brainless.
func TestV73CorruptNeuralFallsBackToNB(t *testing.T) {
	src, err := readBrainPackage(brainV4Path(t))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range map[string][]byte{
		"model_nb.json":     src["model_nb.json"],
		"model_neural.json": src["model_neural.json"],
		"weights.bin":       src["weights.bin"][:1000], // truncated
		"knowledge.json":    src["knowledge.json"],
	} {
		w, _ := zw.Create(name)
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "corrupt.orbitalbrain")
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := LoadOrbitalBrain(p)
	if err != nil {
		t.Fatalf("corrupt neural must not fail load: %v", err)
	}
	if m.HasNeural() || m.neuralErr == nil {
		t.Fatalf("neural must be dropped with reason, err=%v", m.neuralErr)
	}
	if intent, _, _ := m.Predict("notepad kholo"); intent != "open_app" {
		t.Fatalf("NB fallback Predict=%s want open_app", intent)
	}
	if steps, ask := m.PlanExact("open browser"); len(steps) != 1 || ask != "" {
		t.Fatalf("NB fallback plan=%+v ask=%q", steps, ask)
	}
}

// Format validation: wrong length / params / format rejected.
func TestV73NeuralFormatValidation(t *testing.T) {
	meta := []byte(`{"format":"orbital-neural-v1","version":"4.0.0",
		"nbuckets":16,"dim":4,"hidden":8,"labels":["a","b"],
		"w1_scale":0.01,"w2_scale":0.01,"threshold":0.1,"margin":0.012,
		"params":{"total":999}}`)
	weights := make([]byte, 16*4+4*16+4*8+8*2+4*8+4*2)
	if _, err := parseNeural(meta, weights); err == nil {
		t.Fatal("params mismatch must be rejected")
	}
	metaOK := bytes.Replace(meta, []byte(`"total":999`), []byte(`"total":122`), 1)
	n, err := parseNeural(metaOK, weights)
	if err != nil {
		t.Fatalf("tiny valid neural: %v", err)
	}
	if n.params != 122 { // 64+32+8+16+2
		t.Fatalf("params=%d want 122", n.params)
	}
	if _, err := parseNeural(metaOK, weights[:len(weights)-1]); err == nil {
		t.Fatal("truncated weights must be rejected")
	}
	badFmt := bytes.Replace(metaOK, []byte("orbital-neural-v1"), []byte("orbital-neural-v9"), 1)
	if _, err := parseNeural(badFmt, weights); err == nil {
		t.Fatal("unknown format must be rejected")
	}
	// Empty/whitespace input still forwards (bias-only), no panic.
	if p := n.PredictProba("   "); len(p) != 2 {
		t.Fatalf("empty input probs=%v", p)
	}
}
