package brain

// Orbital Brain v4: pure-Go orbital-neural-v1 inference (v7.3).
// Hashed embedding-bag + MLP intent classifier, int8 weights with
// per-row embedding scales, exactly per orbital-brain-v4-src/SPEC.md
// and inference_ref.py. No cgo, no third-party runtime: ~230k
// multiply-adds per command, weights stay int8 in RAM (~11.3 MB)
// and rows are dequantized on the fly.
//
// The neural model only replaces intent Predict. Every guard stays
// in app code: question-vs-command, close-closes, negation, search /
// Safe Mode, Muse queue routing, approval tiers. Predict blends
// 0.65*neural + 0.35*NB (measured best on held-out, see SPEC.md);
// if the neural half is missing/corrupt the NB v3.1 half of the
// package runs alone, and if the whole package is unusable main
// falls back to the embedded Brain v3 (rollback path unchanged).

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"strings"
)

const (
	neuralFormat        = "orbital-neural-v1"
	neuralEnsembleW     = 0.65 // neural weight; NB gets 0.35
	maxNeuralMetaBytes  = 1 << 20
	maxNeuralWeightByte = 64 << 20
)

type neuralMeta struct {
	Format    string   `json:"format"`
	Version   string   `json:"version"`
	NBuckets  int      `json:"nbuckets"`
	Dim       int      `json:"dim"`
	Hidden    int      `json:"hidden"`
	Labels    []string `json:"labels"`
	W1Scale   float64  `json:"w1_scale"`
	W2Scale   float64  `json:"w2_scale"`
	Threshold float64  `json:"threshold"`
	Margin    float64  `json:"margin"`
	Params    struct {
		Embedding int64 `json:"embedding"`
		MLPW1     int64 `json:"mlp_w1"`
		MLPB1     int64 `json:"mlp_b1"`
		MLPW2     int64 `json:"mlp_w2"`
		MLPB2     int64 `json:"mlp_b2"`
		Total     int64 `json:"total"`
	} `json:"params"`
	Risky []string `json:"risky"`
}

type neuralModel struct {
	meta    neuralMeta
	params  int64  // computed trainable parameter count
	eQ      []int8 // [nbuckets, dim] row-major
	eScales []float32
	w1Q     []int8 // [dim, hidden] row-major
	w2Q     []int8 // [hidden, labels] row-major
	b1      []float32
	b2      []float32
	// labelIndex maps neural label -> position, for ensemble mapping
	// onto the NB label order (never assume identical order).
	labelIndex map[string]int
}

func finiteF64(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// parseNeural validates metadata + weights.bin layout exactly:
// little-endian, no padding, exact length, finite scales/biases,
// and the declared parameter count must match the architecture
// (Brain v4: 49152*224 + 224*512 + 512 + 512*204 + 204 =
// 11,229,900). Any mismatch is an error; the caller then runs the
// NB half alone instead of trusting a malformed neural model.
func parseNeural(metaJSON, weights []byte) (*neuralModel, error) {
	if len(metaJSON) == 0 || len(metaJSON) > maxNeuralMetaBytes {
		return nil, fmt.Errorf("orbital neural: metadata missing or too large")
	}
	if len(weights) == 0 || len(weights) > maxNeuralWeightByte {
		return nil, fmt.Errorf("orbital neural: weights missing or too large")
	}
	var meta neuralMeta
	if err := json.Unmarshal(metaJSON, &meta); err != nil {
		return nil, fmt.Errorf("orbital neural: bad metadata: %w", err)
	}
	if meta.Format != neuralFormat {
		return nil, fmt.Errorf("orbital neural: format %q, want %q", meta.Format, neuralFormat)
	}
	nb, dim, hid, nl := meta.NBuckets, meta.Dim, meta.Hidden, len(meta.Labels)
	if nb < 1 || nb > 1_000_000 || dim < 1 || dim > 1024 ||
		hid < 1 || hid > 4096 || nl < 1 || nl > 512 {
		return nil, fmt.Errorf("orbital neural: bad architecture %dx%dx%d labels=%d", nb, dim, hid, nl)
	}
	seen := make(map[string]bool, nl)
	for _, l := range meta.Labels {
		if l == "" || seen[l] {
			return nil, fmt.Errorf("orbital neural: duplicate/empty label %q", l)
		}
		seen[l] = true
	}
	if !finiteF64(meta.W1Scale) || !finiteF64(meta.W2Scale) ||
		meta.W1Scale == 0 || meta.W2Scale == 0 {
		return nil, fmt.Errorf("orbital neural: bad weight scales")
	}
	if meta.Threshold < 0 || meta.Threshold > 1 || meta.Margin < 0 || meta.Margin > 1 ||
		!finiteF64(meta.Threshold) || !finiteF64(meta.Margin) {
		return nil, fmt.Errorf("orbital neural: bad threshold/margin")
	}
	params := int64(nb)*int64(dim) + int64(dim)*int64(hid) + int64(hid) +
		int64(hid)*int64(nl) + int64(nl)
	if meta.Params.Total != 0 && meta.Params.Total != params {
		return nil, fmt.Errorf("orbital neural: declared params %d, architecture has %d",
			meta.Params.Total, params)
	}
	want := nb*dim + 4*nb + dim*hid + hid*nl + 4*hid + 4*nl
	if len(weights) != want {
		return nil, fmt.Errorf("orbital neural: weights.bin %d bytes, layout needs %d",
			len(weights), want)
	}
	n := &neuralModel{meta: meta, params: params, labelIndex: make(map[string]int, nl)}
	for i, l := range meta.Labels {
		n.labelIndex[l] = i
	}
	off := 0
	takeI8 := func(count int) []int8 {
		out := make([]int8, count)
		for i := range out {
			out[i] = int8(weights[off+i])
		}
		off += count
		return out
	}
	takeF32 := func(count int) ([]float32, error) {
		out := make([]float32, count)
		for i := range out {
			v := math.Float32frombits(binary.LittleEndian.Uint32(weights[off+4*i:]))
			if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
				return nil, fmt.Errorf("orbital neural: non-finite float32 at %d", off+4*i)
			}
			out[i] = v
		}
		off += 4 * count
		return out, nil
	}
	var err error
	n.eQ = takeI8(nb * dim)
	if n.eScales, err = takeF32(nb); err != nil {
		return nil, err
	}
	n.w1Q = takeI8(dim * hid)
	n.w2Q = takeI8(hid * nl)
	if n.b1, err = takeF32(hid); err != nil {
		return nil, err
	}
	if n.b2, err = takeF32(nl); err != nil {
		return nil, err
	}
	if off != len(weights) {
		return nil, fmt.Errorf("orbital neural: layout consumed %d of %d bytes", off, len(weights))
	}
	return n, nil
}

// neuralBuckets: feature extraction must match SPEC.md exactly.
// Unicode lowercase, whitespace split; features w:<word>,
// b:<w1> <w2>, c:<char trigram of " joined "> (code points, not
// bytes); bucket = FNV-1a32(feature UTF-8) mod nbuckets.
// Duplicate buckets are kept (mean pooling counts repeats).
func neuralBuckets(text string, nbuckets int) []int {
	ws := strings.Fields(strings.ToLower(text))
	joined := " " + strings.Join(ws, " ") + " "
	feats := make([]string, 0, len(ws)*2+len(joined))
	for _, w := range ws {
		feats = append(feats, "w:"+w)
	}
	for i := 0; i+1 < len(ws); i++ {
		feats = append(feats, "b:"+ws[i]+" "+ws[i+1])
	}
	r := []rune(joined)
	for i := 0; i+2 < len(r); i++ {
		feats = append(feats, "c:"+string(r[i:i+3]))
	}
	out := make([]int, len(feats))
	h := fnv.New32a()
	for i, f := range feats {
		h.Reset()
		_, _ = h.Write([]byte(f))
		out[i] = int(h.Sum32() % uint32(nbuckets))
	}
	return out
}

// PredictProba is the SPEC forward pass in float64 (matching the
// Python reference): mean-pooled dequantized embedding rows,
// ReLU MLP, softmax. Verified against test_vectors.json.
func (n *neuralModel) PredictProba(text string) []float64 {
	dim, hid, nl := n.meta.Dim, n.meta.Hidden, len(n.meta.Labels)
	idx := neuralBuckets(text, n.meta.NBuckets)
	pooled := make([]float64, dim)
	for _, b := range idx {
		scale := float64(n.eScales[b])
		base := b * dim
		for j := 0; j < dim; j++ {
			pooled[j] += float64(n.eQ[base+j]) * scale
		}
	}
	if len(idx) > 0 {
		inv := 1 / float64(len(idx))
		for j := range pooled {
			pooled[j] *= inv
		}
	}
	h := make([]float64, hid)
	for k := 0; k < hid; k++ {
		s := float64(n.b1[k])
		for j := 0; j < dim; j++ {
			s += pooled[j] * float64(n.w1Q[j*hid+k]) * n.meta.W1Scale
		}
		if s > 0 {
			h[k] = s
		}
	}
	logits := make([]float64, nl)
	mx := math.Inf(-1)
	for l := 0; l < nl; l++ {
		s := float64(n.b2[l])
		for k := 0; k < hid; k++ {
			s += h[k] * float64(n.w2Q[k*nl+l]) * n.meta.W2Scale
		}
		logits[l] = s
		if s > mx {
			mx = s
		}
	}
	probs := make([]float64, nl)
	z := 0.0
	for l := range logits {
		probs[l] = math.Exp(logits[l] - mx)
		z += probs[l]
	}
	for l := range probs {
		probs[l] /= z
	}
	return probs
}

// Predict returns intent/conf/margin with NB-identical semantics.
func (n *neuralModel) Predict(text string) (string, float64, float64) {
	probs := n.PredictProba(text)
	// v7.5: proper top-2 — old loop seeded best=0 then counted
	// label 0 as its own runner-up, margin 0 whenever label 0 won.
	best, second := -1, 0.0
	for i, p := range probs {
		if best < 0 || p > probs[best] {
			if best >= 0 {
				second = probs[best]
			}
			best = i
		} else if p > second {
			second = p
		}
	}
	if best < 0 {
		return "", 0, 0
	}
	return n.meta.Labels[best], probs[best], probs[best] - second
}
