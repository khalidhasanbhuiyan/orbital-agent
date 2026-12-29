package system

import "fmt"

// Capture error codes (v7.21.6): helper compile failure, missing
// permission, preflight failure, capture failure and transport
// failure are distinct. Before this, a swiftc compile error
// (CGDisplayCreateImage unavailable on macOS 26) surfaced as
// permissions=false, sending the user to Privacy settings for a
// problem that was not permission at all.
const (
	ErrHelperCompile      = "helper_compile_failed"
	ErrHelperUnavailable  = "helper_unavailable"
	ErrHelperSigning      = "helper_signing_failed"
	ErrPackagedHelperMiss = "packaged_helper_missing"
	ErrHelperTransport    = "helper_transport_failed"
	ErrPreflightFailed    = "preflight_failed"
	ErrScreenPermission   = "screen_permission_missing"
	ErrCaptureFailed      = "capture_failed"
	ErrEncodeFailed       = "encode_failed"
	ErrCaptureUnsupported = "capture_unsupported"
)

// CaptureError is a typed capture-path error with a stable code.
type CaptureError struct {
	Code string
	Msg  string
}

func (e *CaptureError) Error() string {
	if e.Msg == "" {
		return "[" + e.Code + "]"
	}
	return "[" + e.Code + "] " + e.Msg
}

func captureErr(code, format string, args ...any) *CaptureError {
	return &CaptureError{Code: code, Msg: fmt.Sprintf(format, args...)}
}

// CaptureErrorCode extracts the code from an error, "" if none.
func CaptureErrorCode(err error) string {
	if ce, ok := err.(*CaptureError); ok {
		return ce.Code
	}
	return ""
}

// helperExitCode maps OrbitalCapture exit codes to error codes.
// 3 permission, 4 capture, 5 encode, 6 preflight, 7 unsupported;
// anything else (launch failure, timeout kill, usage) is transport.
func helperExitCode(exit int) string {
	switch exit {
	case 3:
		return ErrScreenPermission
	case 4:
		return ErrCaptureFailed
	case 5:
		return ErrEncodeFailed
	case 6:
		return ErrPreflightFailed
	case 7:
		return ErrCaptureUnsupported
	default:
		return ErrHelperTransport
	}
}
