package brain

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// v7.0 audit S4: model.json read is size-capped before allocation.
func TestV70BrainModelCap(t *testing.T) {
	// Declared size over cap: rejected without reading the stream.
	if _, err := readBrainModelCapped(strings.NewReader("{}"), 1<<40, 1024); err == nil {
		t.Fatal("declared-oversize model must be rejected")
	}
	// Lying header (declared small, stream huge): LimitReader cuts it.
	big := io.LimitReader(&zeroReader{}, 1<<20)
	if _, err := readBrainModelCapped(big, 10, 1024); err == nil {
		t.Fatal("oversize stream must be rejected")
	}
	// Within cap: passes through.
	data, err := readBrainModelCapped(strings.NewReader("{}"), 2, 1024)
	if err != nil || string(data) != "{}" {
		t.Fatalf("small model: %q %v", data, err)
	}
	// End to end: a zip whose model.json declares > cap is refused
	// by LoadOrbitalBrain (zeros compress to a tiny archive).
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("model.json")
	_, _ = io.Copy(w, io.LimitReader(&zeroReader{}, maxBrainModelBytes+1))
	_ = zw.Close()
	path := filepath.Join(t.TempDir(), "big.orbitalbrain")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrbitalBrain(path); err == nil ||
		!strings.Contains(err.Error(), "too large") {
		t.Fatalf("oversize brain package must be refused, got %v", err)
	}
}

type zeroReader struct{}

func (z *zeroReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0
	}
	return len(p), nil
}
