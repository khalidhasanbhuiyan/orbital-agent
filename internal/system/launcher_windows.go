//go:build windows

package system

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"
)

// ShowErrorDialog: plain Bangla+English, never silent (GUI exe has no console).
func ShowErrorDialog(title, msg string) {
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(msg)
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x10|0x1000)
}

func browserCandidates() []string {
	var out []string
	for _, c := range []string{
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Google", "Chrome", "Application", "chrome.exe"),
	} {
		if _, err := os.Stat(c); err == nil {
			out = append(out, c)
		}
	}
	return out
}

// verifyProfileDir creates the dedicated Edge/Chrome profile dir and
// proves it exists and is writable BEFORE launch, logging the result.
// v3.5 silently ignored MkdirAll errors: if the dir could not be created,
// Edge fell back to the user's running profile, --app was handed off, and
// no Orbital window ever appeared for the restyle to find (photo 1).
func verifyProfileDir(profileDir string) error {
	if profileDir == "" {
		return fmt.Errorf("empty profile dir")
	}
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		return fmt.Errorf("create profile dir: %w", err)
	}
	info, err := os.Stat(profileDir)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("profile dir not a directory: %v", err)
	}
	probe := filepath.Join(profileDir, ".orbital-write-probe")
	if err := os.WriteFile(probe, []byte("ok"), 0o600); err != nil {
		return fmt.Errorf("profile dir not writable: %w", err)
	}
	_ = os.Remove(probe)
	log.Printf("browser profile dir verified (created+writable): %s", profileDir)
	return nil
}

// profileInUse reports whether the browser actually populated the profile
// dir (Local State / Default appear within seconds of first launch).
func profileInUse(profileDir string) bool {
	for _, name := range []string{"Local State", "Default"} {
		if _, err := os.Stat(filepath.Join(profileDir, name)); err == nil {
			return true
		}
	}
	return false
}

// LaunchAppWindow: dedicated profile dir (critical: without --user-data-dir,
// Edge/Chrome reuse the user's running profile, the --app request is handed
// to that process which may open a tab/behind/other desktop and our process
// exits instantly with no window found). Verifies the profile dir, returns
// browser name + PID (so the restyle matches PID+class+title, never title
// alone), verifies the process does not die immediately and that the
// profile dir is actually used, tries Edge then Chrome.
func LaunchAppWindow(url, profileDir string) (string, uint32, error) {
	if err := verifyProfileDir(profileDir); err != nil {
		log.Printf("browser profile verify FAILED: %v", err)
		return "", 0, err
	}
	var lastErr error
	for _, bin := range browserCandidates() {
		args := []string{"--app=" + url, "--window-size=340,440", "--no-first-run",
			"--no-default-browser-check", "--disable-features=TranslateUI,msEdgeSidebarV2",
			"--disable-session-crashed-bubble", "--hide-crash-restore-bubble",
			"--user-data-dir=" + profileDir}
		cmd := exec.Command(bin, args...)
		// NO HideWindow: SW_HIDE can create browser first window hidden.
		if err := cmd.Start(); err != nil {
			lastErr = err
			continue
		}
		pid := uint32(cmd.Process.Pid)
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			// Dedicated profile: browser should stay alive. Instant exit = failure.
			lastErr = fmt.Errorf("%s exited immediately: %v", filepath.Base(bin), err)
			continue
		case <-time.After(1200 * time.Millisecond):
		}
		used := profileInUse(profileDir)
		log.Printf("browser launched name=%s pid=%d profile=%s profileInUse=%v",
			filepath.Base(bin), pid, profileDir, used)
		return filepath.Base(bin), pid, nil
	}
	if r := OpenTarget(url); r.OK {
		return "default-browser", 0, nil
	} else {
		lastErr = fmt.Errorf("default browser: %s", r.Message)
	}
	return "", 0, lastErr
}
