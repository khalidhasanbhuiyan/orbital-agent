package brain

import "testing"

func TestNeuralMarginLabel0(t *testing.T) {
	n := &neuralModel{
		meta: neuralMeta{Labels: []string{"first", "second"}, Dim: 1, Hidden: 1, NBuckets: 4, W1Scale: 1, W2Scale: 1},
		eQ:   make([]int8, 4), eScales: []float32{1, 1, 1, 1},
		w1Q: []int8{0}, b1: []float32{1},
		w2Q: []int8{10, -10}, b2: []float32{0, 0},
	}
	label, conf, margin := n.Predict("hello")
	if label != "first" || margin <= 0 || conf <= 0.5 {
		t.Fatalf("label0 margin: %s conf=%v margin=%v", label, conf, margin)
	}
}
