//go:build !windows

package whisper

import "os/exec"

func hideWindow(cmd *exec.Cmd) {}
