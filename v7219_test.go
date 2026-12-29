package main

import (
	"os"
	"strings"
	"testing"
)

// v7.21.9: connect verify diagnostics surface helper signing /
// packaged-helper-missing distinctly, never as permission.
func TestVerifyDiagHelperSigning(t *testing.T) {
	if isSlowCaptureVerify(&verifyError{Stage: "capture", Reason: "helper_signing_failed", PingOK: true}) {
		t.Fatal("signing failure must fail, not degrade")
	}
	if isSlowCaptureVerify(&verifyError{Stage: "capture", Reason: "packaged_helper_missing", PingOK: true}) {
		t.Fatal("packaged helper missing must fail, not degrade")
	}
	d := verifyDiagOf(&verifyError{Stage: "capture", Reason: "helper_signing_failed", PingOK: true})
	for _, k := range []string{"helperErrorCode", "helperError", "packagedHelperMissing", "screenKnown", "captureHelper", "captureIdentity"} {
		if _, ok := d[k]; !ok {
			t.Fatalf("diag missing %s", k)
		}
	}
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"[helper_signing_failed]"`, `"helper_signing_failed"`, `"[packaged_helper_missing]"`, `"packaged_helper_missing"`} {
		if !strings.Contains(string(src), want) {
			t.Fatalf("main.go missing %s", want)
		}
	}
}
