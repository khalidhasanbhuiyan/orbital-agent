//go:build windows

package config

import (
	"syscall"
	"unsafe"
)

var procMoveFileExW = kernel32DLL.NewProc("MoveFileExW")

const (
	movefileReplaceExisting = 0x1
	movefileWriteThrough    = 0x8
)

// replaceFile atomically replaces dest (MoveFileExW REPLACE_EXISTING |
// WRITE_THROUGH): no remove-then-rename window where config is missing.
func replaceFile(tmp, dest string) error {
	t, err := syscall.UTF16PtrFromString(tmp)
	if err != nil {
		return err
	}
	d, err := syscall.UTF16PtrFromString(dest)
	if err != nil {
		return err
	}
	r, _, e := procMoveFileExW.Call(uintptr(unsafe.Pointer(t)),
		uintptr(unsafe.Pointer(d)), movefileReplaceExisting|movefileWriteThrough)
	if r == 0 {
		return e
	}
	return nil
}
