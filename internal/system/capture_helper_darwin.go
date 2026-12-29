//go:build darwin

package system

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"orbital-agent/internal/config"
)

//go:embed orbital_capture.swift
var orbitalCaptureSwift []byte

// CaptureIdentity is only the code-signing identifier NAME for
// the capture helper. It is NOT a stable TCC identity: ad-hoc
// signing has no team anchor, the default designated requirement
// is cdhash-based, and macOS may ask for Screen Recording again
// after an update/recompile. We deliberately do NOT weaken the
// designated requirement to identifier-only (any binary could
// then claim the grant). Stable identity needs Developer ID
// signing + notarization of the whole bundle.
const CaptureIdentity = "io.github.khalidhasanbhuiyan.orbital-agent"

// captureHelperVersion must match helperVersion in the Swift
// source. A prebuilt helper from an older install (binary-swap
// update leaves Contents/Helpers untouched) that does not answer
// this version is stale and gets recompiled from embedded source.
const captureHelperVersion = "orbital-capture-3"

var packagedHelperMissing atomic.Bool

// PackagedHelperMissing reports whether the running .app bundle
// had no current packaged Contents/Helpers/OrbitalCapture (the
// Linux-built zip ships Helpers empty). The runtime-compiled
// Application Support helper is used instead; this is surfaced
// in permission/connect diagnostics, distinct from permission.
func PackagedHelperMissing() bool { return packagedHelperMissing.Load() }

var (
	helperMu    sync.Mutex
	helperPath  string
	helperErr   error
	helperErrAt time.Time
	helperReady bool
)

// bundleRoot returns the .app path containing this executable, or "".
func bundleRoot() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if i := strings.Index(exe, ".app/"); i >= 0 {
		return exe[:i+4]
	}
	return ""
}

// verifyHelperSignature checks the helper's code signature
// before it is ever executed. An unsigned/invalid helper is
// never run: its TCC identity would be unstable anyway.
func verifyHelperSignature(p string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "codesign", "--verify", "--strict", p).CombinedOutput()
	if err != nil {
		return captureErr(ErrHelperSigning,
			"capture helper signature verify failed for %s: %v %s. Helper was not run. This is not a Privacy permission problem.",
			p, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func helperVersionOK(p string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, p, "version").Output()
	return err == nil && strings.TrimSpace(string(out)) == captureHelperVersion
}

// ensureCaptureHelper returns the helper path. A packaged helper
// in the bundle is used as-is; otherwise it compiles once (swiftc)
// into Application Support ONLY. Runtime NEVER writes, recompiles
// or chmods inside the .app bundle: that would break the bundle's
// code signature seal (local ad-hoc signing included). Success is cached; failure is cached only
// briefly so installing Command Line Tools / fixing the cause and
// pressing Re-check can recover without restarting Orbital.
// Compile failure is its own error code, never permission-missing.
func ensureCaptureHelper() (string, error) {
	helperMu.Lock()
	defer helperMu.Unlock()
	if helperReady {
		return helperPath, nil
	}
	if helperErr != nil && time.Since(helperErrAt) < 2*time.Minute {
		return "", helperErr
	}
	p, err := buildCaptureHelper()
	if err != nil {
		helperErr, helperErrAt = err, time.Now()
		return "", err
	}
	helperPath, helperReady, helperErr = p, true, nil
	return p, nil
}

func buildCaptureHelper() (string, error) {
	// Prebuilt helper shipped in the bundle wins, if current.
	packagedMissing := false
	if root := bundleRoot(); root != "" {
		p := filepath.Join(root, "Contents", "Helpers", "OrbitalCapture")
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			if err := verifyHelperSignature(p); err != nil {
				// Unsigned/invalid packaged helper: never run it.
				// Fall through to a signed runtime helper in
				// Application Support; if that signing also
				// fails, helper_signing_failed surfaces.
				packagedMissing = true
			} else if helperVersionOK(p) {
				packagedHelperMissing.Store(false)
				return p, nil
			} else {
				// Stale helper (old SDK/API): fall through to compile
				// into Application Support; never overwrite the bundle.
				packagedMissing = true
			}
		} else {
			// Linux-built zip: Contents/Helpers is empty.
			packagedMissing = true
		}
	}
	packagedHelperMissing.Store(packagedMissing)
	swiftc, err := exec.LookPath("swiftc")
	if err != nil {
		if _, serr := os.Stat("/usr/bin/swiftc"); serr == nil {
			swiftc = "/usr/bin/swiftc"
		} else if packagedMissing {
			return "", captureErr(ErrPackagedHelperMiss,
				"no packaged OrbitalCapture helper in the app bundle and swiftc not found to build one; install Xcode Command Line Tools (xcode-select --install), then Re-check. This is not a permission problem.")
		} else {
			return "", captureErr(ErrHelperUnavailable,
				"swiftc not found; install Xcode Command Line Tools (xcode-select --install), then Re-check. This is not a permission problem.")
		}
	}
	// Application Support only (stable-signed, one identity).
	// Writing into Contents/Helpers at runtime would break the
	// signed bundle seal, so the bundle is read-only at runtime.
	dirs := []string{filepath.Join(config.ConfigDir(), "mac-shell")}
	arch := runtime.GOARCH // arm64 | amd64
	if arch == "amd64" {
		arch = "x86_64"
	}
	var lastErr error
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			lastErr = captureErr(ErrHelperCompile, "create helper dir: %v", err)
			continue
		}
		src := filepath.Join(dir, "OrbitalCapture.swift")
		out := filepath.Join(dir, "OrbitalCapture")
		if data, err := os.ReadFile(src); err != nil || string(data) != string(orbitalCaptureSwift) {
			tmp := src + ".tmp"
			if err := os.WriteFile(tmp, orbitalCaptureSwift, 0o644); err != nil {
				lastErr = captureErr(ErrHelperCompile, "write helper source: %v", err)
				continue
			}
			if err := os.Rename(tmp, src); err != nil {
				lastErr = captureErr(ErrHelperCompile, "install helper source: %v", err)
				continue
			}
			_ = os.Remove(out)
		}
		if _, err := os.Stat(out); err == nil {
			if err := verifyHelperSignature(out); err == nil && helperVersionOK(out) {
				_ = os.Chmod(out, 0o755)
				return out, nil
			}
			// Unsigned/invalid or stale cached helper: never run
			// it; remove and rebuild+sign below.
			_ = os.Remove(out)
		}
		// Compile to a temp binary, sign, then atomically replace,
		// so a failed compile never leaves a half-written helper.
		tmpOut := out + ".tmp"
		_ = os.Remove(tmpOut)
		ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
		cmd := exec.CommandContext(ctx, swiftc, "-O",
			"-target", arch+"-apple-macos14.0",
			"-o", tmpOut, src,
			"-framework", "CoreGraphics", "-framework", "ApplicationServices",
			"-framework", "AVFoundation", "-framework", "ImageIO",
			"-framework", "ScreenCaptureKit")
		b, err := cmd.CombinedOutput()
		cancel()
		if err != nil {
			_ = os.Remove(tmpOut)
			lastErr = captureErr(ErrHelperCompile,
				"swiftc capture helper: %v %s", err, strings.TrimSpace(string(b)))
			continue
		}
		_ = os.Chmod(tmpOut, 0o755)
		// Ad-hoc sign with the bundle identifier name only;
		// default (cdhash) designated requirement, NOT weakened
		// to identifier-only. TCC re-approval may be needed
		// after update/recompile. Signing failure is its own
		// error and the helper is
		// NOT installed or run unsigned.
		if outb, err := exec.Command("codesign", "--force", "--sign", "-",
			"--identifier", CaptureIdentity,
			tmpOut).CombinedOutput(); err != nil {
			_ = os.Remove(tmpOut)
			lastErr = captureErr(ErrHelperSigning,
				"codesign capture helper: %v %s. Helper was not run. This is not a Privacy permission problem.",
				err, strings.TrimSpace(string(outb)))
			continue
		}
		if err := verifyHelperSignature(tmpOut); err != nil {
			_ = os.Remove(tmpOut)
			lastErr = err
			continue
		}
		if err := os.Rename(tmpOut, out); err != nil {
			_ = os.Remove(tmpOut)
			lastErr = captureErr(ErrHelperCompile, "install capture helper: %v", err)
			continue
		}
		_ = os.Chmod(out, 0o755)
		if !helperVersionOK(out) {
			lastErr = captureErr(ErrHelperCompile,
				"compiled capture helper does not answer version %s", captureHelperVersion)
			continue
		}
		return out, nil
	}
	if lastErr == nil {
		lastErr = captureErr(ErrHelperCompile, "capture helper build failed")
	}
	return "", lastErr
}

type preflightState struct {
	Screen         bool   `json:"screen"`
	Accessibility  bool   `json:"accessibility"`
	Microphone     bool   `json:"microphone"`
	PreflightError string `json:"preflightError"`
	HelperVersion  string `json:"helperVersion"`
}

// runHelper runs the helper and maps exit codes to typed errors.
func runHelper(timeout time.Duration, args ...string) ([]byte, string, error) {
	p, err := ensureCaptureHelper()
	if err != nil {
		return nil, "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, p, args...).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return nil, p, captureErr(helperExitCode(ee.ExitCode()),
				"capture helper %s: %s", strings.Join(args, " "),
				strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, p, captureErr(ErrHelperTransport,
			"capture helper %s: %v", strings.Join(args, " "), err)
	}
	return out, p, nil
}

// helperPreflight asks the capture helper itself (its TCC identity
// is the one that captures). Preflight never prompts. A helper
// compile/transport failure returns a typed error so callers do
// not report it as permission missing.
func helperPreflight() (preflightState, string, error) {
	out, p, err := runHelper(15*time.Second, "preflight")
	if err != nil {
		return preflightState{}, p, err
	}
	var st preflightState
	if err := json.Unmarshal(out, &st); err != nil {
		return preflightState{}, p, captureErr(ErrHelperTransport,
			"capture helper preflight output unreadable: %v", err)
	}
	if st.PreflightError != "" {
		// CGPreflight said granted but ScreenCaptureKit verify
		// failed: distinct preflight failure, screen unknown.
		return st, p, captureErr(ErrPreflightFailed, "%s", st.PreflightError)
	}
	return st, p, nil
}

// captureViaHelper captures to pngPath through the helper. Caller
// must preflight; the helper also fails fast (exit 3) if the
// permission is missing, so it never captures without permission
// and never prompts.
func captureViaHelper(pngPath string) error {
	_, _, err := runHelper(25*time.Second, "capture", pngPath)
	if err != nil && CaptureErrorCode(err) == ErrCaptureUnsupported {
		// macOS < 14: no SCScreenshotManager. Caller already
		// preflighted the grant; screencapture is the fallback.
		// Its TCC identity may differ, so this can prompt once
		// on old macOS — documented limit, not the macOS 26 path.
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if out, ferr := exec.CommandContext(ctx, "/usr/sbin/screencapture", "-x", pngPath).CombinedOutput(); ferr != nil {
			return captureErr(ErrCaptureFailed, "screencapture fallback: %v %s",
				ferr, strings.TrimSpace(string(out)))
		}
		return nil
	}
	return err
}
