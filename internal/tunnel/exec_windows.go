//go:build windows

package tunnel

import (
	"os/exec"
	"syscall"
)

// hideWindow prevents a console window flashing up for cloudflared.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

func killProcessTree(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
