package updater

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"orbital-agent/internal/config"
)

func TestV721PendingConfirm(t *testing.T) {
	pendingPathForTest = filepath.Join(t.TempDir(), "update-pending.json")
	defer func() { pendingPathForTest = "" }()

	// New version running: confirmed + marker cleared.
	writePending(config.Version, "restart")
	if note := ConfirmPendingUpdate(); !strings.HasPrefix(note, "updated:") {
		t.Fatalf("confirm note %q", note)
	}
	if _, err := os.Stat(pendingPathForTest); !os.IsNotExist(err) {
		t.Fatal("pending marker must clear after confirm")
	}

	// Old version still running: one specific failure, cleared, no loop.
	writePending("99.0.0", "install")
	note := ConfirmPendingUpdate()
	if !strings.HasPrefix(note, "failed:UPD-") || !strings.Contains(note, "did not install") {
		t.Fatalf("failure note %q", note)
	}
	if again := ConfirmPendingUpdate(); again != "" {
		t.Fatalf("failure must show once only, got %q", again)
	}
}

func TestV721AttemptsCapAndSums(t *testing.T) {
	pendingPathForTest = filepath.Join(t.TempDir(), "update-pending.json")
	defer func() { pendingPathForTest = "" }()
	for i := 1; i <= 3; i++ {
		if n := recordUpdateFailure("7.21.0"); n != i {
			t.Fatalf("attempt %d != %d", n, i)
		}
	}
	if updateFailureCount("7.21.0") != 3 || updateFailureCount("7.22.0") != 0 {
		t.Fatal("attempt counts wrong / new version must reset")
	}
	if !isSumsAsset("SHA256SUMS-mac.txt") || !isSumsAsset("SHA256SUMS") || isSumsAsset("OrbitalAgent.exe") {
		t.Fatal("sums asset detection wrong (Mac update defect)")
	}
	if got := sanitizeUpdateReason("failed https://github.com/x/y C:\\Users\\safin\\a"); strings.Contains(got, "github.com") || strings.Contains(got, "safin") {
		t.Fatalf("sanitize leaked: %q", got)
	}
}
