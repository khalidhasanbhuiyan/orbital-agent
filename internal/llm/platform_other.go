//go:build !windows

package llm

import (
	"os/exec"
	"syscall"
)

// Sidecar in its own process group: quit kills the whole tree.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
func hideFolder(path string) {}
func killProc(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Process.Kill()
	}
}
func gpuAvailable() bool { return false }

func assignJob(cmd *exec.Cmd) {}
