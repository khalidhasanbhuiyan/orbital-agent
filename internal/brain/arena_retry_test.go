package brain

import (
	"testing"
	"time"

	"orbital-agent/internal/system"
)

func TestShouldRetryStepGate(t *testing.T) {
	failed := system.ActionResult{OK: false, Outcome: system.OutcomeFailed}
	unknown := system.ActionResult{OK: true, Outcome: system.OutcomeUnknown}
	for _, action := range []string{"open", "window", "screenshot", "reply"} {
		if !shouldRetryStep(PlanStep{Action: action}, failed, false) {
			t.Errorf("%s failed must be retryable", action)
		}
	}
	for _, action := range []string{"click", "click_at", "type", "hotkey", "scroll", "media", "shell", "close_app", "lock", "clipboard"} {
		if shouldRetryStep(PlanStep{Action: action}, failed, false) {
			t.Errorf("%s must never auto-retry", action)
		}
	}
	if shouldRetryStep(PlanStep{Action: "open"}, unknown, false) {
		t.Error("unknown outcome must never retry")
	}
	if shouldRetryStep(PlanStep{Action: "open"}, failed, true) {
		t.Error("stopped must never retry")
	}
	if shouldRetryStep(PlanStep{Action: "open"}, system.ActionResult{OK: true, Outcome: system.OutcomeSucceeded}, false) {
		t.Error("succeeded must not retry")
	}
}

func TestWaitStepInterruptibleByStop(t *testing.T) {
	system.SetStopped(false)
	defer system.SetStopped(false)
	done := make(chan system.ActionResult, 1)
	go func() {
		res, _ := runStep(&PlanStep{Action: "wait", Target: "5000"}, "en")
		done <- res
	}()
	time.Sleep(60 * time.Millisecond)
	system.SetStopped(true)
	select {
	case res := <-done:
		if res.OK || res.Outcome != system.OutcomeFailed {
			t.Fatalf("interrupted wait = %+v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("wait step did not interrupt on Stop")
	}
}
