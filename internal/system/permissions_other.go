//go:build !darwin

package system

import "runtime"

// CheckPermissions: non-Mac platforms have no TCC gate here.
func probePermissions() PermissionState {
	return EvaluatePermissions(runtime.GOOS, true, true, true, true)
}

func OpenPermissionSettings(which string) ActionResult {
	return ActionResult{OK: false, Action: "open_settings",
		Message: "Permission settings are a Mac feature."}
}

func IsTranslocated() bool { return false }
