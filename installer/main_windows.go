//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var (
	user32          = syscall.NewLazyDLL("user32.dll")
	procMessageBoxW = user32.NewProc("MessageBoxW")
	advapi32        = syscall.NewLazyDLL("advapi32.dll")
	procRegCreate   = advapi32.NewProc("RegCreateKeyExW")
	procRegSet      = advapi32.NewProc("RegSetValueExW")
	procRegDelete   = advapi32.NewProc("RegDeleteValueW")
	procRegDelKey   = advapi32.NewProc("RegDeleteKeyW")
	procRegClose    = advapi32.NewProc("RegCloseKey")
)

const (
	mbOK         = 0x00000000
	mbYesNo      = 0x00000004
	mbIconInfo   = 0x00000040
	mbIconQuest  = 0x00000020
	mbIconError  = 0x00000010
	mbDefButton2 = 0x00000100 // default = No (data deletion question)
	idYes        = 6
	hkeyCurrent  = 0x80000001
	keySetValue  = 0x0002
	regSZ        = 1
	regDWORD     = 4
)

func msgBox(text, title string, flags uintptr) int {
	t, _ := syscall.UTF16PtrFromString(text)
	ti, _ := syscall.UTF16PtrFromString(title)
	r, _, _ := procMessageBoxW.Call(0, uintptr(unsafe.Pointer(t)),
		uintptr(unsafe.Pointer(ti)), flags)
	return int(r)
}

func askYesNo(text string) bool {
	return msgBox(text, AppName+" Setup", mbYesNo|mbIconQuest) == idYes
}

// askYesNoDefaultNo: destructive opt-in questions default to No.
func askYesNoDefaultNo(text string) bool {
	return msgBox(text, AppName+" Setup", mbYesNo|mbIconQuest|mbDefButton2) == idYes
}

func regSetString(keyPath, name, value string) error {
	kp, _ := syscall.UTF16PtrFromString(keyPath)
	var h syscall.Handle
	r, _, _ := procRegCreate.Call(hkeyCurrent, uintptr(unsafe.Pointer(kp)), 0, 0, 0,
		keySetValue, 0, uintptr(unsafe.Pointer(&h)), 0)
	if r != 0 {
		return fmt.Errorf("registry create %s: %d", keyPath, r)
	}
	defer procRegClose.Call(uintptr(h))
	np, _ := syscall.UTF16PtrFromString(name)
	vp, _ := syscall.UTF16PtrFromString(value)
	r, _, _ = procRegSet.Call(uintptr(h), uintptr(unsafe.Pointer(np)), 0, regSZ,
		uintptr(unsafe.Pointer(vp)), uintptr((len(syscall.StringToUTF16(value)))*2))
	if r != 0 {
		return fmt.Errorf("registry set %s: %d", name, r)
	}
	return nil
}

func regSetDWORD(keyPath, name string, value uint32) error {
	kp, _ := syscall.UTF16PtrFromString(keyPath)
	var h syscall.Handle
	r, _, _ := procRegCreate.Call(hkeyCurrent, uintptr(unsafe.Pointer(kp)), 0, 0, 0,
		keySetValue, 0, uintptr(unsafe.Pointer(&h)), 0)
	if r != 0 {
		return fmt.Errorf("registry create %s: %d", keyPath, r)
	}
	defer procRegClose.Call(uintptr(h))
	np, _ := syscall.UTF16PtrFromString(name)
	r, _, _ = procRegSet.Call(uintptr(h), uintptr(unsafe.Pointer(np)), 0, regDWORD,
		uintptr(unsafe.Pointer(&value)), 4)
	if r != 0 {
		return fmt.Errorf("registry set %s: %d", name, r)
	}
	return nil
}

func regDeleteValue(keyPath, name string) {
	kp, _ := syscall.UTF16PtrFromString(keyPath)
	var h syscall.Handle
	r, _, _ := procRegCreate.Call(hkeyCurrent, uintptr(unsafe.Pointer(kp)), 0, 0, 0,
		keySetValue, 0, uintptr(unsafe.Pointer(&h)), 0)
	if r != 0 {
		return
	}
	defer procRegClose.Call(uintptr(h))
	np, _ := syscall.UTF16PtrFromString(name)
	procRegDelete.Call(uintptr(h), uintptr(unsafe.Pointer(np)))
}

func regDeleteKey(keyPath string) {
	kp, _ := syscall.UTF16PtrFromString(keyPath)
	procRegDelKey.Call(hkeyCurrent, uintptr(unsafe.Pointer(kp)))
}

func makeShortcut(lnkPath, target, workDir string) error {
	_ = os.MkdirAll(filepath.Dir(lnkPath), 0o755)
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive",
		"-WindowStyle", "Hidden", "-Command", ShortcutScript(lnkPath, target, workDir))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Run()
}

// writeExe replaces the installed exe in place (update). A running
// old exe is renamed aside first; Windows allows renaming a running
// exe, so update works without killing Orbital.
func writeExe(path string, data []byte) error {
	if _, err := os.Stat(path); err == nil {
		old := path + ".old"
		_ = os.Remove(old)
		if err := os.Rename(path, old); err != nil {
			return fmt.Errorf("close Orbital first, then run Setup again (%v)", err)
		}
		if err := os.WriteFile(path, data, 0o755); err != nil {
			// Roll back: never delete the only good copy.
			_ = os.Remove(path)
			_ = os.Rename(old, path)
			return err
		}
		_ = os.Remove(old)
		return nil
	}
	return os.WriteFile(path, data, 0o755)
}

func install(o Options) error {
	if !ValidatePayload(payload) {
		return fmt.Errorf("this Setup file is incomplete/corrupt — download OrbitalSetup.exe again")
	}
	dir := o.Dir
	if dir == "" {
		dir = InstallDir(os.Getenv("LOCALAPPDATA"))
	}
	// Never install into/over the data dirs: uninstall must not be
	// able to recursively delete downloaded models/settings.
	if err := ValidateInstallDirAgainst(dir,
		ProtectedDataDirs(os.Getenv("LOCALAPPDATA"), os.Getenv("APPDATA"))); err != nil {
		return err
	}
	clean, err := CleanInstallDir(dir)
	if err != nil {
		return err
	}
	dir = clean
	// Install/update touches ONLY the install dir + shortcuts +
	// registry. Models/engine/settings elsewhere are kept as-is,
	// so a previously downloaded model is reused, not re-downloaded.
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	exePath := filepath.Join(dir, ExeName)
	if err := writeExe(exePath, payload); err != nil {
		return err
	}
	// Uninstaller = copy of this setup (payload ignored on uninstall).
	if self, err := os.Executable(); err == nil {
		if b, err := os.ReadFile(self); err == nil {
			_ = writeExe(filepath.Join(dir, UninstallName), b)
		}
	}
	// Collect step errors: a partial install must not claim
	// full success (exe itself is already in place).
	var stepErrs []string
	note := func(what string, err error) {
		if err != nil {
			stepErrs = append(stepErrs, what)
		}
	}
	note("Start Menu shortcut", makeShortcut(StartMenuShortcut(os.Getenv("APPDATA")), exePath, dir))
	if o.wantDesktop() {
		note("Desktop shortcut", makeShortcut(DesktopShortcut(os.Getenv("USERPROFILE")), exePath, dir))
	}
	for name, value := range RegistryValues(dir) {
		note("uninstall registry", regSetString(UninstallKey, name, value))
	}
	note("uninstall registry", regSetDWORD(UninstallKey, "NoModify", 1))
	note("uninstall registry", regSetDWORD(UninstallKey, "NoRepair", 1))
	if o.wantAutostart() {
		note("autostart", regSetString(RunKey, RunValueName, AutostartCommand(dir)))
	} else {
		regDeleteValue(RunKey, RunValueName)
	}
	if !o.NoLaunch {
		cmd := exec.Command(exePath)
		cmd.Dir = dir
		note("launch", cmd.Start())
	}
	if len(stepErrs) > 0 {
		return fmt.Errorf("Orbital installed, but some steps failed: %s. Run Setup again or open Orbital from its folder", strings.Join(stepErrs, ", "))
	}
	return nil
}

func uninstall(o Options) error {
	dir := o.Dir
	if dir == "" {
		// Uninstall.exe lives in the install dir.
		if self, err := os.Executable(); err == nil &&
			strings.EqualFold(filepath.Base(self), UninstallName) {
			dir = filepath.Dir(self)
		} else {
			dir = InstallDir(os.Getenv("LOCALAPPDATA"))
		}
	}
	clean, err := CleanInstallDir(dir)
	if err != nil {
		return err
	}
	dir = clean
	if !HasInstallMarker(dir, func(p string) bool { _, e := os.Stat(p); return e == nil }) {
		return fmt.Errorf("that folder does not contain Orbital Agent; nothing removed")
	}
	// Deletion plan: install dir only, unless the user explicitly
	// chose RemoveData. Downloaded models/engine/settings survive
	// by default and are auto-detected after a reinstall.
	plan, err := UninstallPlan(dir, os.Getenv("LOCALAPPDATA"),
		os.Getenv("APPDATA"), o.RemoveData)
	if err != nil {
		return err
	}
	regDeleteValue(RunKey, RunValueName)
	regDeleteKey(UninstallKey)
	_ = os.Remove(StartMenuShortcut(os.Getenv("APPDATA")))
	_ = os.Remove(DesktopShortcut(os.Getenv("USERPROFILE")))
	// Remove planned dirs after this process exits (self-delete).
	// Dirs travel via environment, never interpolated into the
	// command line (v7.5: /DIR cmd injection), and were validated;
	// only fixed placeholder names are built into the command.
	var parts []string
	env := os.Environ()
	for i, d := range plan {
		name := fmt.Sprintf("ORBITAL_UNINSTALL_DIR_%d", i)
		env = append(env, name+"="+d)
		parts = append(parts, `rmdir /s /q "%`+name+`%"`)
	}
	cmd := exec.Command("cmd.exe", "/C",
		"ping 127.0.0.1 -n 3 >nul & "+strings.Join(parts, " & "))
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Start()
}

func main() {
	o := ParseArgs(os.Args[1:])
	if o.Uninstall {
		if !o.Silent {
			if !askYesNo("Remove Orbital Agent from this PC?\n\nYour downloaded Local LLM models, engine and settings stay on this PC and will be found automatically if you install Orbital again — no re-download.") {
				return
			}
			if !o.RemoveData {
				o.RemoveData = askYesNoDefaultNo("Also delete your downloaded Local LLM models, engine and settings?\n\nNo (recommended): keep them for a future install, no re-download.\nYes: delete them permanently. This cannot be undone.")
			}
		}
		if err := uninstall(o); err != nil {
			if !o.Silent {
				msgBox("Uninstall failed: "+err.Error(), AppName+" Setup", mbOK|mbIconError)
			}
			os.Exit(1)
		}
		if !o.Silent {
			msgBox("Orbital Agent removed.", AppName+" Setup", mbOK|mbIconInfo)
		}
		return
	}
	if !o.Silent {
		dir := InstallDir(os.Getenv("LOCALAPPDATA"))
		if !askYesNo(fmt.Sprintf("Install Orbital Agent v%s permanently?\n\nLocation: %s\nStart Menu shortcut included. No admin needed.\n\nOrbital v%s ইনস্টল করবেন?", Version(), dir, Version())) {
			return
		}
		if o.Autostart == nil {
			o.Autostart = boolp(askYesNo("Start Orbital automatically when Windows starts?\n\nWindows চালু হলে Orbital নিজে থেকে চালু হবে?"))
		}
		if o.Desktop == nil {
			o.Desktop = boolp(askYesNo("Create a Desktop shortcut?\n\nDesktop-এ shortcut রাখবেন?"))
		}
	}
	if err := install(o); err != nil {
		if !o.Silent {
			msgBox("Install failed: "+err.Error(), AppName+" Setup", mbOK|mbIconError)
		}
		os.Exit(1)
	}
	if !o.Silent {
		msgBox("Orbital Agent installed. Open it anytime from Start Menu or Desktop — no need to open the download file again.\n\nইনস্টল হয়ে গেছে। এখন থেকে Start Menu/Desktop থেকে খুলুন।", AppName+" Setup", mbOK|mbIconInfo)
	}
}
