//go:build !windows

package tunnel

import (
	"os/exec"
	"syscall"
)

// hideWindow (unix): tunnel helper gets its own process group so
// Stop/quit kills the whole tree (ssh/cloudflared children too),
// nothing keeps running in the background after Orbital closes.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	_ = cmd.Process.Kill()
}
