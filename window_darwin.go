//go:build darwin

package main

import (
	_ "embed"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"orbital-agent/internal/config"
)

//go:embed macos/OrbitalShell.swift
var orbitalShellSwift []byte

var nativeWindowOpen atomic.Bool

// shellProc tracks the Swift pill shell child so quit can kill it.
// Without this, backend os.Exit orphaned the shell: pill + menu-bar
// icon stayed alive in the background with a dead page.
var shellMu sync.Mutex
var shellCmd *exec.Cmd

// killNativeShell terminates the pill shell process group and reaps
// it. Called on every quit path (UI Quit, tray, signal, updater).
func killNativeShell() {
	shellMu.Lock()
	cmd := shellCmd
	shellCmd = nil
	shellMu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	_ = syscall.Kill(-pid, syscall.SIGTERM) // whole group
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		<-done
	}
}

// openNativeWindow (macOS): run the native NSPanel+WKWebView pill shell
// (OrbitalShell, shipped in Orbital.app). If the prebuilt shell is missing
// but swiftc exists, compile the embedded Swift source once into the
// config dir. Last resort: default browser (honest fallback, logged).
func (a *app) openNativeWindow(url string) windowResult {
	if !nativeWindowOpen.CompareAndSwap(false, true) {
		return windowAlreadyOpen
	}
	defer nativeWindowOpen.Store(false)

	shell := findShell()
	if shell == "" {
		shell = buildShellOnce()
	}
	if shell == "" {
		log.Printf("macOS pill shell unavailable (no OrbitalShell, no swiftc); opening UI in browser: %s", url)
		_ = exec.Command("open", url).Start()
		return windowAlreadyOpen
	}
	cmd := exec.Command(shell, url)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = append(os.Environ(),
		"ORBITAL_INSTANCE_TOKEN="+a.instanceTok,
		// Shell watchdog snapshots backend descendants (tunnel/LLM
		// sidecar) so even a SIGKILLed backend leaves nothing behind.
		"ORBITAL_BACKEND_PID="+strconv.Itoa(os.Getpid()))
	if err := cmd.Start(); err != nil {
		log.Printf("pill shell start failed: %v", err)
		return windowClosed
	}
	shellMu.Lock()
	shellCmd = cmd
	shellMu.Unlock()
	err := cmd.Wait()
	shellMu.Lock()
	if shellCmd == cmd {
		shellCmd = nil
	}
	shellMu.Unlock()
	if err != nil {
		log.Printf("pill shell exited: %v", err)
	}
	// Shell closed/quit (menu Quit, Cmd+Q, X): caller quits the
	// whole system — backend, tunnel, relay, voice. No background.
	return windowClosed
}

func findShell() string {
	if exe, err := os.Executable(); err == nil {
		for _, cand := range []string{
			filepath.Join(filepath.Dir(exe), "OrbitalShell"),
			filepath.Join(filepath.Dir(exe), "..", "Helpers", "OrbitalShell"),
		} {
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand
			}
		}
	}
	return ""
}

func buildShellOnce() string {
	swiftc, err := exec.LookPath("swiftc")
	if err != nil {
		if _, err := os.Stat("/usr/bin/swiftc"); err == nil {
			swiftc = "/usr/bin/swiftc"
		} else {
			return ""
		}
	}
	// Compile into Application Support ONLY. Runtime never writes
	// into the .app bundle (Contents/MacOS included): that breaks
	// the bundle code-signature seal. Ad-hoc signing below is NOT
	// a stable TCC identity; re-approval may be needed.
	dir := filepath.Join(config.ConfigDir(), "mac-shell")
	_ = os.MkdirAll(dir, 0o700)
	src := filepath.Join(dir, "OrbitalShell.swift")
	out := filepath.Join(dir, "OrbitalShell")
	if data, err := os.ReadFile(src); err != nil || string(data) != string(orbitalShellSwift) {
		if err := os.WriteFile(src, orbitalShellSwift, 0o600); err != nil {
			return ""
		}
		_ = os.Remove(out)
	}
	if _, err := os.Stat(out); err == nil {
		return out
	}
	log.Printf("compiling macOS pill shell (one time)…")
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x86_64"
	}
	cmd := exec.Command(swiftc, "-O", "-target", arch+"-apple-macos14.0", "-o", out, src, "-framework", "AppKit", "-framework", "WebKit")
	if b, err := cmd.CombinedOutput(); err != nil {
		log.Printf("swiftc shell build failed: %v %s", err, string(b))
		return ""
	}
	// Ad-hoc sign with identifier name only; default cdhash
	// designated requirement, NOT weakened to identifier-only.
	// TCC grants may need re-approval after update/recompile.
	// Stable identity needs Developer ID signing + notarization.
	if b, err := exec.Command("codesign", "--force", "--sign", "-",
		"--identifier", "io.github.khalidhasanbhuiyan.orbital-agent",
		out).CombinedOutput(); err != nil {
		log.Printf("shell signing failed, not running unsigned shell: %v %s", err, string(b))
		_ = os.Remove(out)
		return ""
	}
	return out
}

func webview2MissingDialog() {}
