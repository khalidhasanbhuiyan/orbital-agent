package main

import (
	"os"
	"strings"
	"testing"
)

func TestV711VerifyChunk(t *testing.T) {
	b, _ := os.ReadFile("main.go")
	s := string(b)
	for _, w := range []string{"capture_screen_chunk", "bridgeVerifyAttempts = 5", "25 * time.Second"} {
		if !strings.Contains(s, w) {
			t.Fatal(w)
		}
	}
}
