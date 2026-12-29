package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"orbital-agent/internal/aiconnect"
	"orbital-agent/internal/credstore"
)

// Bridge/brain-switch/label regressions:
// 1. Connected proof has no idle expiry (selector vs connectStatus
// disagreed after 15 min: Ready+museConnected, label waiting).
// 2. Invalid brain ids fail without cancelling current work.
// 3. app.js label refresh wiring (uiSync -> brain selector).
func TestV7282MuseProofNoIdleExpiry(t *testing.T) {
	a, _ := testApp(t)
	a.museLastCall.Store(time.Now().Add(-2 * time.Hour).UnixNano())
	a.museConnectedGen.Store(a.tokenGen.Load())
	if a.museProofCurrent() {
		t.Fatal("stale Muse call must not claim live connected")
	}
	a.museLastCall.Store(time.Now().UnixNano())
	if !a.museProofCurrent() || !a.museConnectedNow(true) {
		t.Fatal("recent Muse call must count as connected")
	}
	a.clearMuseConnected()
	if a.museProofCurrent() || a.museConnectedNow(true) {
		t.Fatal("disconnect/rotate/stop must clear the proof")
	}
	// Stale generation never counts.
	a.museLastCall.Store(time.Now().UnixNano())
	a.museConnectedGen.Store(a.tokenGen.Load() + 1)
	if a.museProofCurrent() {
		t.Fatal("proof from another token generation must not count")
	}
}

func TestV7282InvalidBrainSelectCancelsNothing(t *testing.T) {
	a, _ := testApp(t)
	a.ai = aiconnect.New(a.store, credstore.NewMemory())
	ctx, done := a.beginInflight(context.Background())
	defer done()
	epoch := a.brainEpoch.Load()
	for _, id := range []string{"", "  ", "mcp", "unknown-brain"} {
		if err := a.selectBrain(id); err == nil {
			t.Fatalf("selectBrain(%q) must fail", id)
		}
	}
	select {
	case <-ctx.Done():
		t.Fatal("failed brain switch must not cancel in-flight work")
	default:
	}
	if a.brainEpoch.Load() != epoch {
		t.Fatal("failed brain switch must not bump brain epoch")
	}
	if a.ai.Selection() != "orbital" {
		t.Fatalf("selection changed on failed switch: %q", a.ai.Selection())
	}
}

func TestV7282LabelRefreshContracts(t *testing.T) {
	js, err := os.ReadFile("internal/web/static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	j := string(js)
	for _, want := range []string{
		// uiSync connect change refreshes the brain dropdown label.
		"prevConnectState", "prevMuseConnected",
		"state.museConnected !== prevMuseConnected) refreshBrainSelector()",
		"brainSelectorInflight",
		// Focused-dropdown stale labels rebuild on blur.
		`$("brainSelect").addEventListener("blur"`,
		// Transient update-check failure keeps the bell badge.
		`else if (d && d.state === "up_to_date") notifyState.app = null;`,
		`else if (st && st.state === "up_to_date") notifyState.brain = null;`,
		// Model picker shows backend truth after a failed test.
		"const curModel = (bp && bp.model) || prevModel;",
		// Bridge MuseEnabled is not "connected" in AI summary/card.
		`p.auth !== "bridge"`, "museOpt.connected",
	} {
		if !strings.Contains(j, want) {
			t.Fatalf("app.js missing label contract %q", want)
		}
	}
}
