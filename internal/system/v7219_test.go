package system

import (
	"os"
	"path/filepath"

	"orbital-agent/internal/config"
	"strings"
	"testing"
)

// v7.21.9: helper codesign failure is its own code, the helper
// is never run unsigned, and a missing packaged helper is
// distinct from permission missing.
func TestHelperSigningFailedDistinct(t *testing.T) {
	if ErrHelperSigning != "helper_signing_failed" {
		t.Fatalf("signing code %q", ErrHelperSigning)
	}
	if ErrPackagedHelperMiss != "packaged_helper_missing" {
		t.Fatalf("packaged code %q", ErrPackagedHelperMiss)
	}
	for _, c := range []string{ErrHelperCompile, ErrHelperUnavailable, ErrScreenPermission, ErrPreflightFailed} {
		if c == ErrHelperSigning || c == ErrPackagedHelperMiss {
			t.Fatalf("code %q not distinct", c)
		}
	}
	src, err := os.ReadFile("capture_helper_darwin.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	if strings.Contains(s, "_ = exec.Command(\"codesign\"") {
		t.Fatal("codesign result must not be ignored")
	}
	for _, want := range []string{
		"ErrHelperSigning",
		"ErrPackagedHelperMiss",
		"verifyHelperSignature",
		"Helper was not run",
		"packagedHelperMissing.Store",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("capture helper missing %q", want)
		}
	}
	// Signing check must come before installing/running helper.
	si := strings.Index(s, "codesign capture helper")
	ri := strings.Index(s, "os.Rename(tmpOut, out)")
	if si < 0 || ri < 0 || si > ri {
		t.Fatal("signing failure must be handled before helper install")
	}
}

// v7.21.9: health marker in Application Support with version,
// never beside the executable inside the signed bundle; helper,
// shell and Swift sources also compile/write only there.
func TestHealthyMarkerInAppSupport(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	if err := writeHealthyMarker(); err != nil {
		t.Fatal(err)
	}
	if got := healthyMarkerVersion(); got == "" {
		t.Fatal("marker must record version")
	}
	// Marker path is under the config dir, not beside the exe.
	exe, _ := os.Executable()
	if strings.HasPrefix(config.HealthyMarkerPath(), filepath.Dir(exe)) && !strings.HasPrefix(config.HealthyMarkerPath(), dir) {
		t.Fatal("marker beside executable")
	}
	for _, fn := range []string{"system_darwin.go", "launcher_windows.go", "capture_helper_darwin.go", "../../window_darwin.go", "../../internal/updater/updater.go"} {
		b, err := os.ReadFile(fn)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		if strings.Contains(s, `+ ".healthy"`) || strings.Contains(s, `+".healthy"`) {
			t.Fatalf("%s still writes healthy beside executable", fn)
		}
	}
	up, _ := os.ReadFile("../../internal/updater/updater.go")
	if !strings.Contains(string(up), "os.Remove(config.HealthyMarkerPath())") {
		t.Fatal("updater must remove Application Support healthy marker")
	}
	helper, _ := os.ReadFile("capture_helper_darwin.go")
	shell, _ := os.ReadFile("../../window_darwin.go")
	for name, s := range map[string]string{"helper": string(helper), "shell": string(shell)} {
		if !strings.Contains(s, `filepath.Join(config.ConfigDir(), "mac-shell")`) {
			t.Fatalf("%s must write Swift source/binary in Application Support", name)
		}
	}
	if strings.Contains(string(shell), "_ = exec.Command(\"codesign\"") {
		t.Fatal("shell codesign result must not be ignored")
	}
}
