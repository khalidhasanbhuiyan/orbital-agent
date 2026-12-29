package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"orbital-agent/internal/aiconnect"
	"orbital-agent/internal/config"
	"orbital-agent/internal/credstore"
	"orbital-agent/internal/muse"
	"orbital-agent/internal/relay"
)

// v7.25 permanent pairing: Connect never rotates the token, paired
// intent persists, brain/model change never disconnects, explicit
// Disconnect revokes, label truthful vs bridge state.
func TestV725PermanentPairing(t *testing.T) {
	t.Setenv("ORBITAL_RELAY_URL", "")
	srv := httptest.NewServer(relay.NewServer().Handler())
	defer srv.Close()
	a, h := testApp(t)
	cookie, csrf := login(t, a, h)
	a.creds = credstore.NewMemory()
	a.ai = aiconnect.New(a.store, a.creds)
	a.mcpSrv = &muse.Server{Store: a.store, Approvals: a.approvals, Token: a.museToken, OnCall: a.onMuseCall}
	_, _ = a.store.Update(func(c *config.Config) { c.RelayURL = srv.URL })

	tok1 := a.museToken()
	_ = v77Post(t, h, cookie, csrf, "/api/connect/start", `{}`)
	if !a.store.Get().MusePaired {
		t.Fatal("Connect must set persistent MusePaired")
	}
	if a.museToken() != tok1 {
		t.Fatal("Connect must NOT rotate pairing token (permanent room)")
	}
	// Wait for relay ready, then selector label state must be ready
	// (paired+waiting), never not_connected.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, rs := a.bridgeStates(); rs == "ready" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, rs := a.bridgeStates(); rs != "ready" {
		t.Fatalf("relay never ready: %v", a.connectStatus())
	}
	sel := a.brainSelector()
	found := false
	for _, o := range sel["options"].([]brainOption) {
		if o.ID == "muse" {
			found = true
			if o.Status == "not_connected" {
				t.Fatalf("bridge ready but Muse label status=%q (label lie)", o.Status)
			}
			if o.Status != "ready" && o.Status != "connected" {
				t.Fatalf("paired ready bridge status=%q, want ready|connected", o.Status)
			}
		}
	}
	if !found {
		t.Fatal("muse option missing")
	}
	// Second Connect + brain changes: token/room/paired unchanged.
	_ = v77Post(t, h, cookie, csrf, "/api/connect/start", `{}`)
	_ = a.selectBrain("muse")
	_ = a.selectBrain("orbital")
	_ = a.selectBrain("muse")
	if a.museToken() != tok1 || !a.store.Get().MusePaired {
		t.Fatal("re-Connect/brain change must never disconnect or rotate")
	}
	if ep := a.relayClient().Endpoint(); !strings.Contains(ep, "room="+relay.RoomFor(tok1)) {
		t.Fatalf("endpoint room changed: %q", ep)
	}
	// Explicit Disconnect: paired cleared + old pairing revoked.
	_ = v77Post(t, h, cookie, csrf, "/api/connect/disconnect", `{}`)
	if a.store.Get().MusePaired {
		t.Fatal("Disconnect must clear MusePaired")
	}
	if a.museToken() == tok1 {
		t.Fatal("Disconnect must revoke old pairing token")
	}
}

// Auto-reconnect on startup only when paired.
func TestV725AutoReconnectOnlyWhenPaired(t *testing.T) {
	t.Setenv("ORBITAL_RELAY_URL", "")
	srv := httptest.NewServer(relay.NewServer().Handler())
	defer srv.Close()
	a, _ := testApp(t)
	a.creds = credstore.NewMemory()
	a.mcpSrv = &muse.Server{Store: a.store, Approvals: a.approvals, Token: a.museToken, OnCall: a.onMuseCall}
	_, _ = a.store.Update(func(c *config.Config) { c.RelayURL = srv.URL })
	a.autoReconnectMuse()
	if _, rs := a.bridgeStates(); rs == "ready" || rs == "connecting" {
		t.Fatalf("unpaired must not auto-connect, relay=%q", rs)
	}
	tok := a.museToken()
	a.setMusePaired(true)
	a.autoReconnectMuse()
	defer a.relayClient().Stop()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, rs := a.bridgeStates(); rs == "ready" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, rs := a.bridgeStates(); rs != "ready" {
		t.Fatalf("paired auto-reconnect never ready: %v", a.connectStatus())
	}
	if a.museToken() != tok {
		t.Fatal("auto-reconnect must reuse same token/room")
	}
}

// Frontend contract: label maps status; i18n keys exist EN+BN.
func TestV725LabelContract(t *testing.T) {
	js, _ := os.ReadFile("internal/web/static/app.js")
	i18n, _ := os.ReadFile("internal/web/static/i18n.js")
	j, i := string(js), string(i18n)
	for _, want := range []string{`st === "ready"`, `t("brain_ready")`, `t("brain_connecting")`} {
		if !strings.Contains(j, want) {
			t.Errorf("app.js label mapping missing %s", want)
		}
	}
	if strings.Contains(j, `if (!o.connected) label += " — " + t("brain_not_connected");`) {
		t.Error("blanket not-connected label must be gone")
	}
	for _, want := range []string{`brain_ready: "ready"`, `brain_ready: "প্রস্তুত"`, `brain_connecting: "connecting"`, `brain_connecting: "যুক্ত হচ্ছে"`} {
		if !strings.Contains(i, want) {
			t.Errorf("i18n missing %s", want)
		}
	}
	_ = http.MethodGet
}
