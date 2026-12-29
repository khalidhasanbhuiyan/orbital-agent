package main

// v7.23.3 opt-in learning system. Consent default OFF: while OFF
// nothing is queued and nothing is sent (no silent collection).
// While ON, anonymized instruction/mode/action/outcome/correction
// rows queue locally (visible + deletable in Settings) and a batch
// summary is sent through the Muse relay queue only when Muse is
// actually connected. See docs/LEARNING-SYSTEM.md.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"orbital-agent/internal/config"
	"orbital-agent/internal/learning"
)

// shareStore is per-app (its own config dir) and created under
// learnMu: the old process-global Once shared one queue across app
// instances and raced on the a.learnShare assignment.
func (a *app) shareStore() *learning.ShareStore {
	a.learnMu.Lock()
	defer a.learnMu.Unlock()
	return a.shareStoreLocked()
}

// shareStoreLocked: caller holds learnMu.
func (a *app) shareStoreLocked() *learning.ShareStore {
	if a.learnShare == nil {
		dir := config.ConfigDir()
		if a.store != nil {
			dir = a.store.Dir()
		}
		a.learnShare = learning.NewShare(dir)
	}
	return a.learnShare
}

// purgeLearningShare clears the queue under the same seam lock as
// enqueue, so a revoke can never interleave with a consent-checked
// enqueue and leave a row collected under the old consent.
func (a *app) purgeLearningShare() {
	a.learnMu.Lock()
	a.shareStoreLocked().Clear()
	a.learnMu.Unlock()
}

// learningConsentEffective: agreement completed AND toggle ON.
// Before the first-run agreement nothing is collected or sent,
// even though the agreement toggle itself defaults ON.
func (a *app) learningConsentEffective() bool {
	cfg := a.store.Get()
	return cfg.LearningAgreementDone && cfg.LearningShareConsent
}

// enqueueLearningShare queues one anonymized row, consent-gated.
func (a *app) enqueueLearningShare(instruction, action, outcome, correction string) {
	mode := ""
	if a.ai != nil {
		mode = a.ai.Selection()
	}
	if mode == "" {
		mode = "orbital"
	}
	// Consent check + enqueue are one seam: a revoke purge either
	// happens entirely before (consent reads off, nothing queued)
	// or entirely after (purge removes this row too).
	a.learnMu.Lock()
	if !a.learningConsentEffective() {
		a.learnMu.Unlock()
		return
	}
	a.shareStoreLocked().Enqueue(instruction, mode, action, outcome, correction)
	a.learnMu.Unlock()
	a.kickLearningSync()
}

// Auto-sync (v7.24.0): consent ON -> batches sync to the backend
// (relay worker /learning) in the background. No manual send, no
// Muse pairing needed. Offline/failure keeps the local queue and
// retries on the next kick (new row) or 5-minute tick.
// learnSyncMu serializes batch POSTs process-wide. The auto-sync
// loop is process-global (one production app): starting one loop
// per app instance would race manual sends and multiply tickers.
var learnSyncMu sync.Mutex
var learnKick = make(chan struct{}, 1)
var learnSyncOnce sync.Once

func (a *app) kickLearningSync() {
	select {
	case learnKick <- struct{}{}:
	default:
	}
}

func (a *app) startLearningAutoSync() {
	learnSyncOnce.Do(func() {
		go func() {
			tick := time.NewTicker(5 * time.Minute)
			defer tick.Stop()
			a.kickLearningSync() // sync leftovers from last session
			for {
				select {
				case <-learnKick:
				case <-tick.C:
				}
				_, _ = a.syncLearningBatch()
			}
		}()
	})
}

func (a *app) learningSyncURL() string {
	if a.learnSyncURL != nil {
		return a.learnSyncURL()
	}
	u := a.relayURL()
	u = strings.Replace(u, "wss://", "https://", 1)
	u = strings.Replace(u, "ws://", "http://", 1)
	if u == "" {
		return ""
	}
	return u + "/learning"
}

// syncLearningBatch POSTs the anonymized queue to the backend and
// drains locally only after the backend accepts it.
func (a *app) syncLearningBatch() (int, string) {
	if !a.learningConsentEffective() {
		return 0, "consent_off"
	}
	learnSyncMu.Lock()
	defer learnSyncMu.Unlock()
	entries := a.shareStore().List()
	if len(entries) == 0 {
		return 0, "empty"
	}
	if len(entries) > 50 {
		entries = entries[:50] // chunk: worker body/row caps
	}
	url := a.learningSyncURL()
	if url == "" {
		return 0, "no_backend"
	}
	rows := make([]map[string]string, 0, len(entries))
	for _, e := range entries {
		rows = append(rows, map[string]string{
			"instruction": e.Instruction, "mode": e.Mode,
			"action": e.Action, "outcome": e.Outcome,
			"correction": e.Correction,
		})
	}
	body, _ := json.Marshal(map[string]any{
		"version": config.Version, "entries": rows,
	})
	client := a.learnHTTP
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	// Consent recheck inside the lock, immediately before the POST:
	// a revoke that landed while this batch was being built (or
	// while it waited for the lock) must stop the send, and the
	// queued rows are purged with it (Arena audit).
	if !a.learningConsentEffective() {
		a.purgeLearningShare()
		return 0, "consent_off"
	}
	resp, err := client.Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		return 0, "offline" // queue kept, auto-retry later
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, "backend_error"
	}
	ids := map[string]bool{}
	for _, e := range entries {
		ids[e.ID] = true
	}
	if a.learningConsentEffective() {
		a.shareStore().DrainIDs(ids)
	} else {
		a.purgeLearningShare() // revoked mid-POST: nothing stays queued
	}
	return len(entries), ""
}

// sendLearningBatch kept for the status endpoint; auto-sync is the
// normal path, this just triggers one sync attempt now.
func (a *app) sendLearningBatch() (int, string) { return a.syncLearningBatch() }

func (a *app) registerLearningShareRoutes(mux *http.ServeMux) {
	a.startLearningAutoSync()
	mux.HandleFunc("/api/learning/share", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"ok": true,
			"consent":       a.learningConsentEffective(),
			"agreementDone": a.store.Get().LearningAgreementDone,
			"entries":       a.shareStore().List()})
	})
	mux.HandleFunc("/api/learning/share/delete", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		var req struct {
			ID string `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		writeJSON(w, map[string]any{"ok": a.shareStore().Delete(req.ID),
			"entries": a.shareStore().List()})
	})
	mux.HandleFunc("/api/learning/share/clear", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		a.purgeLearningShare()
		writeJSON(w, map[string]any{"ok": true, "entries": []any{}})
	})
	mux.HandleFunc("/api/learning/share/send", func(w http.ResponseWriter, r *http.Request) {
		if !postOnly(w, r) {
			return
		}
		n, reason := a.sendLearningBatch()
		writeJSON(w, map[string]any{"ok": reason == "", "sent": n,
			"reason": reason, "entries": a.shareStore().List(),
			"detail": fmt.Sprintf("sent=%d reason=%s", n, reason)})
	})
}
