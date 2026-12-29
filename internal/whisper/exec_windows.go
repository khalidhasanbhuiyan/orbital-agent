//go:build windows

package whisper

import (
	"os/exec"
	"syscall"
)

// hideWindow prevents a console window flashing up for whisper-cli.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
