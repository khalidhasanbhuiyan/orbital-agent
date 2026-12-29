//go:build windows

package config

import (
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

// Single-instance lock via LockFileEx (released by Windows on exit/crash).
var (
	kernel32DLL    = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx = kernel32DLL.NewProc("LockFileEx")
)

const lockfileExclusiveLock = 0x2
const lockfileFailImmediately = 0x1

type overlapped struct {
	Internal, InternalHigh uintptr
	Offset, OffsetHigh     uint32
	HEvent                 uintptr
}

func AcquireInstanceLock() (func(), bool) {
	dir := ConfigDir()
	_ = os.MkdirAll(dir, 0o700)
	f, err := os.OpenFile(filepath.Join(dir, "orbital.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return func() {}, false // lock open error = NOT acquired (fail closed)
	}
	var ov overlapped
	r, _, _ := procLockFileEx.Call(f.Fd(),
		lockfileExclusiveLock|lockfileFailImmediately, 0, 1, 0,
		uintptr(unsafe.Pointer(&ov)))
	if r == 0 {
		_ = f.Close()
		return func() {}, false
	}
	return func() { _ = f.Close() }, true
}
