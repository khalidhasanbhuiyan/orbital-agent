//go:build windows

package llm

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

func hideFolder(path string) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		return
	}
	_ = windows.SetFileAttributes(p, attrs|windows.FILE_ATTRIBUTE_HIDDEN)
}

func killProc(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

// gpuAvailable: a Vulkan loader present means a GPU driver is
// installed; the Vulkan engine then offloads layers, CPU fallback
// if start fails.
func gpuAvailable() bool {
	for _, dir := range []string{os.Getenv("SystemRoot"), `C:\Windows`} {
		if dir == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, "System32", "vulkan-1.dll")); err == nil {
			return true
		}
	}
	return false
}

// assignJob puts the sidecar in a Job Object with kill-on-close so
// it can never outlive Orbital (crash/quit/update).
func assignJob(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		return
	}
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE,
		false, uint32(cmd.Process.Pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(proc)
	_ = windows.AssignProcessToJobObject(job, proc)
	// Job handle intentionally kept open for process lifetime;
	// closing it (Orbital exit) kills the sidecar.
}
