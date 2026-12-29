package system

import (
	"os"
	"strings"
	"testing"
)

// v7.21.8: runtime must never write/recompile/chmod inside the
// signed .app bundle. Packaged helper is used as-is; otherwise the
// helper compiles into Application Support (config dir) only.
func TestRuntimeNeverWritesInsideBundle(t *testing.T) {
	helper, err := os.ReadFile("capture_helper_darwin.go")
	if err != nil {
		t.Fatal(err)
	}
	h := string(helper)
	if strings.Contains(h, `dirs = append(dirs, filepath.Join(root, "Contents", "Helpers"))`) {
		t.Fatal("capture helper compile dirs must not include bundle Contents/Helpers")
	}
	if strings.Contains(h, "os.Chmod(p,") {
		t.Fatal("packaged helper must not be chmodded inside the bundle")
	}
	if !strings.Contains(h, `filepath.Join(config.ConfigDir(), "mac-shell")`) {
		t.Fatal("helper must compile into Application Support config dir")
	}
	shell, err := os.ReadFile("../../window_darwin.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(shell)
	if strings.Contains(s, "bundleDir") || strings.Contains(s, ".wtest-") {
		t.Fatal("shell must not compile into the bundle")
	}
	if !strings.Contains(s, `filepath.Join(config.ConfigDir(), "mac-shell")`) {
		t.Fatal("shell must compile into Application Support config dir")
	}
	build, err := os.ReadFile("../../macos/build-mac.sh")
	if err != nil {
		t.Fatal(err)
	}
	b := string(build)
	for _, want := range []string{
		"Contents/Helpers/OrbitalCapture",
		"Contents/MacOS/OrbitalShell",
		"codesign --verify --deep --strict",
		"Contents/Helpers is empty",
	} {
		if !strings.Contains(b, want) {
			t.Fatalf("build-mac.sh missing %q", want)
		}
	}
	if strings.Contains(b, "--deep --sign") {
		t.Fatal("bundle must be signed without --deep so nested DRs survive")
	}
}
