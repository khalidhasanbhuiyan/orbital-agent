//go:build !windows

package config

import (
	"os"
	"path/filepath"
	"syscall"
)

// AcquireInstanceLock takes a best-effort single-instance file lock.
// Returns (release, true) when acquired; (_, false) when another Orbital
// instance already holds it. The lock is released by the OS on exit/crash,
// so there is no stale-lock problem.
func AcquireInstanceLock() (func(), bool) {
	dir := ConfigDir()
	_ = os.MkdirAll(dir, 0o700)
	f, err := os.OpenFile(filepath.Join(dir, "orbital.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return func() {}, false // lock open error = NOT acquired (fail closed)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return func() {}, false
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, true
}
