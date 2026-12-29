package main

import (
	"os"
	"strings"
	"testing"

	"orbital-agent/internal/config"
)

func TestV712BrainV5Relay(t *testing.T) {
	if config.Version != "7.28.20" {
		t.Fatalf("version %q", config.Version)
	}
	b, _ := os.ReadFile("build.sh")
	if !strings.Contains(string(b), "orbital-relay.awsafahsan770.workers.dev") {
		t.Fatal("relay default not baked in build.sh")
	}
	// Confidence gate: neural meta threshold/margin override NB gate
	// (Brain v5 ships 0.30/0.06) in orbitalbrain.go.
	ob, _ := os.ReadFile("internal/brain/orbitalbrain.go")
	for _, w := range []string{"m.Threshold = neural.meta.Threshold", "m.Margin = neural.meta.Margin", "conf < m.Threshold || margin < m.Margin"} {
		if !strings.Contains(string(ob), w) {
			t.Fatal(w)
		}
	}
}
