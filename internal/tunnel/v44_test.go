package tunnel

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestStagePersistAndDiagRedacted(t *testing.T) {
	stubVerify(t, true)
	bin := fakeBinary(t, `echo "https://brave-otter-1234.trycloudflare.com token=secret123" >&2; sleep 5`)
	overrideFinder(t, func(string) string { return bin })
	m := New(t.TempDir(), 47891)
	if err := m.Start(false); err != nil {
		t.Fatal(err)
	}
	st := waitForState(t, m, "ready")
	if st["stage"] != "Ready — Muse can connect." || st["detailCode"] != "Ready" || st["stageBn"] == "" || st["errorCode"] != "" {
		t.Fatalf("stage fields %v", st)
	}
	joined := strings.Join(st["diagLog"].([]string), "\n")
	if strings.Contains(joined, "trycloudflare") || strings.Contains(joined, "secret123") {
		t.Fatalf("diag leaks: %s", joined)
	}
	m.Stop()
}

func TestProtocolFallback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fake")
	}
	stubVerify(t, true)
	dir := t.TempDir()
	counter := filepath.Join(dir, "count")
	bin := filepath.Join(dir, "cloudflared")
	script := "#!/bin/sh\n" +
		"n=$(cat " + counter + " 2>/dev/null || echo 0); n=$((n+1)); echo $n > " + counter + "\n" +
		"if [ \"$n\" -lt 2 ]; then echo 'protocol blocked' >&2; exit 1; fi\n" +
		"echo 'https://brave-otter-1234.trycloudflare.com' >&2; sleep 5\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	overrideFinder(t, func(string) string { return bin })
	m := New(dir, 47891)
	if err := m.Start(false); err != nil {
		t.Fatal(err)
	}
	st := waitForState(t, m, "ready")
	if st["attempt"].(int) < 2 {
		t.Fatalf("fallback attempt not used: %v", st)
	}
	m.Stop()
}

func TestFailedStagePersistsWithCode(t *testing.T) {
	stubVerify(t, false)
	bin := fakeBinary(t, `echo "https://brave-otter-1234.trycloudflare.com" >&2; sleep 5`)
	overrideFinder(t, func(string) string { return bin })
	m := New(t.TempDir(), 47891)
	if err := m.Start(false); err != nil {
		t.Fatal(err)
	}
	st := waitForState(t, m, "failed")
	if st["errorCode"] == "" || st["stageBn"] == "" || len(st["diagLog"].([]string)) == 0 {
		t.Fatalf("failed stage must persist with code+diag: %v", st)
	}
}
