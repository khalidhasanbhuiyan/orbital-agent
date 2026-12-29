//go:build darwin

package system

import (
	"os"
	"os/exec"
	"strings"
)

// probePermissions probes (cached by CheckPermissions; preflight
// only, never requests) macOS TCC state without prompting, via
// the capture helper itself: CGPreflight/AXIsProcessTrusted report
// the CALLING process, so the old osascript/JXA probe reported
// osascript's permission (always missing) and Orbital kept asking
// even with the toggle ON. The old Apple Events probe also
// triggered its own Automation prompt; it is no longer probed
// (reported true, enforced when an action actually needs it).
// Orbital never captures audio, so "System Audio Recording Only"
// is not required.
func probePermissions() PermissionState {
	pf, helper, err := helperPreflight()
	st := EvaluatePermissions("darwin", pf.Accessibility, pf.Screen, pf.Microphone, true)
	st.ScreenKnown = err == nil
	if err != nil {
		// Helper compile/transport/preflight failure is NOT
		// permission missing: screen state is unknown, and the
		// user must not be sent to Privacy settings for it.
		st.HelperErrorCode = CaptureErrorCode(err)
		st.HelperError = err.Error()
		st.Warning = "Capture helper problem [" + st.HelperErrorCode + "]: " + err.Error() +
			" This is not a Privacy permission problem; do not toggle Screen Recording for it."
	}
	st.PackagedHelperMissing = PackagedHelperMissing()
	st.CaptureHelper = helper
	st.CaptureIdentity = CaptureIdentity
	if exe, err := os.Executable(); err == nil {
		st.RunningPath = exe
	}
	var warn string
	st.BundlePath, st.InApplications, st.Signing, warn = bundleDiagnostics()
	if st.BundlePath != "" {
		d := codeSignDiagOf(st.BundlePath)
		st.CodeIdentifier, st.Signature = d.Identifier, d.Signature
		st.TeamIdentifier, st.CDHash = d.TeamIdentifier, d.CDHash
		st.DesignatedRequirement = d.DesignatedRequirement
	}
	if helper != "" {
		hd := codeSignDiagOf(helper)
		st.HelperCDHash, st.HelperDesignatedReq = hd.CDHash, hd.DesignatedRequirement
	}
	// Honest: ad-hoc/unsigned has no stable TCC identity.
	st.ReapprovalMayBeNeeded = st.Signing != "developer-id"
	if st.Warning == "" {
		st.Warning = warn
	}
	if !pf.Screen && err == nil { // only a real preflight "no" is permission missing
		msg := "Screen Recording is not granted to Orbital's capture identity (" +
			CaptureIdentity + "). Turn ON Orbital in System Settings > Privacy & Security > " +
			"Screen & System Audio Recording, then press Re-check. Connect will not ask again until then."
		if st.Warning != "" {
			st.Warning += " " + msg
		} else {
			st.Warning = msg
		}
	}
	return st
}

// bundleDiagnostics: TCC grants are tied to the exact app copy +
// signing identity. Running from Downloads, a duplicate copy
// ("Orbital 2.app"), or App Translocation means the toggle the user
// turned ON belongs to a different copy than the one running, so
// macOS asks again. Detect and warn once with move instructions.
func bundleDiagnostics() (bundle string, inApps bool, signing, warning string) {
	exe, err := os.Executable()
	if err != nil {
		return "", false, "unknown", ""
	}
	bundle = exe
	if i := strings.Index(exe, ".app/"); i >= 0 {
		bundle = exe[:i+4]
	}
	inApps = bundle == "/Applications/Orbital.app"
	signing = "unsigned"
	if out, err := exec.Command("codesign", "-dv", bundle).CombinedOutput(); err == nil {
		s := string(out)
		switch {
		case strings.Contains(s, "Authority=Developer ID"):
			signing = "developer-id"
		case strings.Contains(s, "Signature=adhoc"):
			signing = "ad-hoc"
		default:
			signing = "signed"
		}
	}
	if !inApps {
		warning = "Orbital is running from " + bundle + ", not /Applications/Orbital.app. " +
			"macOS permissions belong to the exact copy: quit Orbital, move Orbital.app to Applications " +
			"(replace/delete duplicate copies like Orbital 2.app), open it from Applications, then grant permissions once."
	}
	return bundle, inApps, signing, warning
}

// OpenPermissionSettings deep-links to the exact Privacy pane.
func OpenPermissionSettings(which string) ActionResult {
	pane := map[string]string{
		"accessibility": "Privacy_Accessibility",
		"screen":        "Privacy_ScreenCapture",
		"microphone":    "Privacy_Microphone",
		"appleEvents":   "Privacy_Automation",
	}[which]
	if pane == "" {
		pane = "Privacy"
	}
	url := "x-apple.systempreferences:com.apple.preference.security?" + pane
	if err := exec.Command("open", url).Start(); err != nil {
		return ActionResult{OK: false, Action: "open_settings",
			Message: "Could not open System Settings. Open it manually: Privacy & Security."}
	}
	return ActionResult{OK: true, Action: "open_settings",
		Message: "System Settings opened. Grant the permission, then press Re-check in Orbital."}
}

// IsTranslocated: macOS App Translocation (running from a
// quarantined random path) breaks TCC identity + updates; the user
// must move Orbital.app to Applications first.
func IsTranslocated() bool {
	exe, err := os.Executable()
	return err == nil && strings.Contains(exe, "/AppTranslocation/")
}

// codeSignDiagOf reads identifier/signature/team/CDHash/DR type.
// Best-effort diagnostics only; never changes trust decisions.
func codeSignDiagOf(path string) CodeSignDiag {
	dv, _ := exec.Command("codesign", "-dvvv", path).CombinedOutput()
	req, _ := exec.Command("codesign", "-d", "-r-", path).CombinedOutput()
	return ParseCodeSignDiag(string(dv), string(req))
}
