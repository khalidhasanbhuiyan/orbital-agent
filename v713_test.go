package main

import (
	"os"
	"strings"
	"testing"
)

func TestV713FileUploadUI(t *testing.T) {
	html, _ := os.ReadFile("internal/web/static/index.html")
	js, _ := os.ReadFile("internal/web/static/app.js")
	for _, w := range []string{"btnAttach", "fileInput", "attachChips"} {
		if !strings.Contains(string(html), w) {
			t.Fatal(w)
		}
	}
	for _, w := range []string{"/api/files", "attachmentIds", "dragover", "paste"} {
		if !strings.Contains(string(js), w) {
			t.Fatal(w)
		}
	}
}
