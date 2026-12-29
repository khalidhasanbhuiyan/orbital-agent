package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"orbital-agent/internal/brain"
	"orbital-agent/internal/config"
	"orbital-agent/internal/security"
	"orbital-agent/internal/system"
)

// Arena audit: a consent revoke landing while a sync batch waits
// for the sync lock must stop the POST and purge the queue.
func TestArenaLearningRevokeDuringSync(t *testing.T) {
	a, _ := testApp(t)
	_, _ = a.store.Update(func(c *config.Config) {
		c.LearningShareConsent = true
		c.LearningAgreementDone = true
	})
	a.shareStore().Clear()
	a.enqueueLearningShare("open chrome", "open", "done", "")
	if len(a.shareStore().List()) != 1 {
		t.Fatal("setup: queue must hold one row")
	}
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	a.learnSyncURL = func() string { return srv.URL + "/learning" }

	learnSyncMu.Lock()
	done := make(chan string, 1)
	go func() {
		_, reason := a.syncLearningBatch()
		done <- reason
	}()
	time.Sleep(50 * time.Millisecond) // batch is queued behind the lock
	_, _ = a.store.Update(func(c *config.Config) { c.LearningShareConsent = false })
	learnSyncMu.Unlock()
	select {
	case reason := <-done:
		if reason != "consent_off" {
			t.Fatalf("sync reason = %q, want consent_off", reason)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("sync did not return")
	}
	if hits != 0 {
		t.Fatal("revoked consent must not POST")
	}
	if len(a.shareStore().List()) != 0 {
		t.Fatal("revoked consent must purge the queue")
	}
}

// Arena audit: config-handler revoke purges the share queue.
func TestArenaConfigRevokePurgesLearningQueue(t *testing.T) {
	a, h := testApp(t)
	cookie, csrf := login(t, a, h)
	post := func(body string) {
		req := httptest.NewRequest("POST", "http://127.0.0.1:47891/api/config", strings.NewReader(body))
		req.Host = "127.0.0.1:47891"
		req.Header.Set("Origin", "http://127.0.0.1:47891")
		req.Header.Set("X-Orbital-CSRF", csrf)
		req.AddCookie(&http.Cookie{Name: security.CookieName, Value: cookie})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("config POST %s -> %d %s", body, rec.Code, rec.Body.String())
		}
	}
	grantAndQueue := func() {
		_, _ = a.store.Update(func(c *config.Config) {
			c.LearningShareConsent = true
			c.LearningAgreementDone = true
		})
		a.shareStore().Clear()
		a.enqueueLearningShare("open chrome", "open", "done", "")
		if len(a.shareStore().List()) != 1 {
			t.Fatal("setup: queue must hold one row")
		}
	}
	grantAndQueue()
	post(`{"learningShareConsent":false}`)
	if len(a.shareStore().List()) != 0 {
		t.Fatal("learningShareConsent=false must purge queue")
	}
	grantAndQueue()
	post(`{"learningAgreementDone":false}`)
	if len(a.shareStore().List()) != 0 {
		t.Fatal("learningAgreementDone=false must purge queue")
	}
}

// Arena audit: no learning record/share while a password field is
// focused.
func TestArenaRecordLearningSuppressedOnPasswordFocus(t *testing.T) {
	a, _ := testApp(t)
	_, _ = a.store.Update(func(c *config.Config) {
		c.LearningShareConsent = true
		c.LearningAgreementDone = true
	})
	a.shareStore().Clear()
	a.learnStore().Clear()
	old := focusedPasswordProbe
	focusedPasswordProbe = func() bool { return true }
	defer func() { focusedPasswordProbe = old }()
	a.recordLearning("open chrome", brain.Response{Engine: "orbital-builtin"})
	if len(a.learnStore().List()) != 0 {
		t.Fatal("password focus must suppress local learning record")
	}
	if len(a.shareStore().List()) != 0 {
		t.Fatal("password focus must suppress learning share")
	}
	focusedPasswordProbe = func() bool { return false }
	a.recordLearning("open chrome", brain.Response{Engine: "orbital-builtin"})
	if len(a.learnStore().List()) != 1 {
		t.Fatal("normal focus must record again")
	}
	a.shareStore().Clear()
}

// Arena audit: dispatch is gated, carries monotonic ID + honest
// outcome; stopAll bumps the gate generation and clears the muse
// queue.
func TestArenaDispatchGateAndStopAll(t *testing.T) {
	a, _ := testApp(t)
	res := a.dispatch("click", "ok", func() system.ActionResult {
		return system.ActionResult{OK: true, Action: "click", Message: "clicked"}
	})
	if res.ID == 0 {
		t.Fatal("dispatch result must carry gate action ID")
	}
	if res.Outcome != system.OutcomeUnknown {
		t.Fatalf("click outcome = %q, want unknown", res.Outcome)
	}
	res2 := a.dispatch("screenshot", "", func() system.ActionResult {
		return system.ActionResult{OK: true, Action: "screenshot", Message: "saved"}
	})
	if res2.ID <= res.ID || res2.Outcome != system.OutcomeSucceeded {
		t.Fatalf("second dispatch = %+v", res2)
	}
	if _, _, ok := a.queueMuseCommand("open chrome", false); !ok {
		t.Fatal("queue muse command failed")
	}
	genBefore := a.actionGate().Generation()
	a.stopAll()
	defer system.SetStopped(false)
	if a.actionGate().Generation() <= genBefore {
		t.Fatal("stopAll must bump gate generation")
	}
	if a.museQueueLen() != 0 {
		t.Fatal("stopAll must clear the muse queue")
	}
}
