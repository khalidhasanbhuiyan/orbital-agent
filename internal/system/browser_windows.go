//go:build windows

package system

import (
	"context"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// OpenBrowser opens a URL in the user's default system browser (OAuth).
// Only https URLs are accepted.
func OpenBrowser(rawURL string) {
	if !strings.HasPrefix(rawURL, "https://") {
		return
	}
	verb, _ := syscall.UTF16PtrFromString("open")
	file, _ := syscall.UTF16PtrFromString(rawURL)
	_, _, _ = procShellExecuteW.Call(0, uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)), 0, 0, 1)
}

// PickFile shows the native Windows file picker (OpenFileDialog) and
// returns the chosen path, or "" if cancelled. kind: "brain" filters
// .gguf/.onnx/.orbitalbrain/.zip; "folder" picks a folder.
func PickFile(kind string) (string, error) {
	filter := "Brain files (*.gguf;*.onnx;*.orbitalbrain;*.zip)|*.gguf;*.onnx;*.orbitalbrain;*.zip|All files (*.*)|*.*"
	script := `
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
Add-Type -AssemblyName System.Windows.Forms
$dlg = New-Object System.Windows.Forms.OpenFileDialog
$dlg.Filter = $env:ORBITAL_PICK_FILTER
$dlg.Title = 'Orbital Brain Manager'
if ($dlg.ShowDialog() -eq [System.Windows.Forms.DialogResult]::OK) { Write-Output $dlg.FileName }
`
	if kind == "folder" {
		script = `
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
Add-Type -AssemblyName System.Windows.Forms
$dlg = New-Object System.Windows.Forms.FolderBrowserDialog
$dlg.Description = 'Orbital Brain Manager'
if ($dlg.ShowDialog() -eq [System.Windows.Forms.DialogResult]::OK) { Write-Output $dlg.SelectedPath }
`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive",
		"-WindowStyle", "Hidden", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Env = append(cmd.Environ(), "ORBITAL_PICK_FILTER="+filter)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}
