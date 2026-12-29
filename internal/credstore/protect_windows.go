//go:build windows

package credstore

import (
	"errors"
	"syscall"
	"unsafe"
)

// DPAPI per-user encryption via crypt32.dll CryptProtectData /
// CryptUnprotectData. Ciphertext is bound to the Windows user account;
// no plaintext secret is ever written to disk, config, UI or logs.
var (
	crypt32            = syscall.NewLazyDLL("crypt32.dll")
	kernel32           = syscall.NewLazyDLL("kernel32.dll")
	procCryptProtect   = crypt32.NewProc("CryptProtectData")
	procCryptUnprotect = crypt32.NewProc("CryptUnprotectData")
	procLocalFree      = kernel32.NewProc("LocalFree")
)

const cryptProtectUIForbidden = 0x1

type dataBlob struct {
	cbData uint32
	pbData *byte
}

func protect(b []byte) ([]byte, error)   { return dpapi(b, true) }
func unprotect(b []byte) ([]byte, error) { return dpapi(b, false) }

func dpapi(in []byte, encrypt bool) ([]byte, error) {
	if len(in) == 0 {
		return nil, errors.New("empty credential")
	}
	src := dataBlob{cbData: uint32(len(in)), pbData: &in[0]}
	var dst dataBlob
	desc, _ := syscall.UTF16PtrFromString("OrbitalAgent AI credential")
	proc := procCryptUnprotect
	if encrypt {
		proc = procCryptProtect
	}
	r, _, err := proc.Call(
		uintptr(unsafe.Pointer(&src)),
		uintptr(unsafe.Pointer(desc)),
		0, 0, 0,
		cryptProtectUIForbidden,
		uintptr(unsafe.Pointer(&dst)),
	)
	if r == 0 {
		return nil, errors.New("DPAPI failed: " + err.Error())
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(dst.pbData)))
	out := make([]byte, dst.cbData)
	copy(out, unsafe.Slice(dst.pbData, dst.cbData))
	return out, nil
}

// BackendName describes the active backend for honest UI/README text.
const BackendName = "Windows DPAPI (CryptProtectData, per-user)"
