//go:build !windows && !darwin

package credstore

// Non-Windows (dev/test only): identity transform; the 0600 file is a mock.
// The shipped Windows exe uses DPAPI (protect_windows.go).
func protect(b []byte) ([]byte, error)   { return append([]byte(nil), b...), nil }
func unprotect(b []byte) ([]byte, error) { return append([]byte(nil), b...), nil }

// BackendName describes the active backend for honest UI/README text.
const BackendName = "file-0600 (dev/mock; Windows exe uses DPAPI)"
