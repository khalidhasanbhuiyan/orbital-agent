package main

import "testing"

func TestSlowCaptureVerifyDegraded(t *testing.T) {
	for _, r := range []string{"timeout", "truncated", "unreachable"} {
		if !isSlowCaptureVerify(&verifyError{Stage: "capture", Reason: r, PingOK: true}) {
			t.Fatalf("%s should degrade, not fail", r)
		}
	}
	if !isSlowCaptureVerify(&verifyError{Stage: "capture", Reason: "http_status", HTTPStatus: 503, PingOK: true}) {
		t.Fatal("503 tunnel busy should degrade")
	}
	for _, e := range []*verifyError{
		{Stage: "capture", Reason: "permission_missing", PingOK: true},
		{Stage: "capture", Reason: "capture_failed", PingOK: true},
		{Stage: "capture", Reason: "no_image", PingOK: true},
		{Stage: "ping", Reason: "timeout"},
		{Stage: "capture", Reason: "timeout"}, // ping not ok
	} {
		if isSlowCaptureVerify(e) {
			t.Fatalf("%+v must fail, not degrade", e)
		}
	}
	d := verifyDiagOf(&verifyError{Stage: "capture", Reason: "timeout", PingOK: true, HTTPStatus: 0})
	for _, k := range []string{"verifyStage", "verifyReason", "verifyPingOk", "verifyCaptureOk", "verifyHttpStatus", "permissionScreen", "bundlePath", "signing"} {
		if _, ok := d[k]; !ok {
			t.Fatalf("diag missing %s", k)
		}
	}
}
