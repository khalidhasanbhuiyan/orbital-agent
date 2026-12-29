package muse

import (
	"encoding/json"
	"strings"
	"testing"

	"orbital-agent/internal/config"
	"orbital-agent/internal/security"
)

func call(t *testing.T, s *Server, name string, args map[string]any) string {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"name": name, "arguments": args})
	res, rpcErr := s.callTool(raw, false)
	if rpcErr != nil {
		t.Fatal(rpcErr.Message)
	}
	b, _ := json.Marshal(res)
	return string(b)
}

func TestDesktopToolsMockVerified(t *testing.T) {
	store := config.NewStoreAt(t.TempDir())
	_, _ = store.Update(func(c *config.Config) { c.DualCheck = false })
	s := &Server{Store: store, Approvals: security.NewApprovals(), Token: func() string { return "tok" }}
	if got := call(t, s, "desktop_ping", nil); !strings.Contains(got, "orbital-ok") {
		t.Fatalf("ping %s", got)
	}
	if got := call(t, s, "desktop_observe", nil); !strings.Contains(got, "stats=") {
		t.Fatalf("observe %s", got[:min(200, len(got))])
	}
	// Out-of-bounds click refused, no approval created.
	if got := call(t, s, "desktop_act", map[string]any{"action": "click", "x": 999999, "y": 10}); !strings.Contains(got, "refused") {
		t.Fatalf("bounds %s", got)
	}
	if len(s.Approvals.Pending()) != 0 {
		t.Fatal("refused click must not create approval")
	}
	// v4.8: ordinary remote click executes immediately (Muse selected).
	if got := call(t, s, "desktop_act", map[string]any{"action": "click", "x": 100, "y": 100}); strings.Contains(got, "Approval required") {
		t.Fatalf("ordinary click must execute: %s", got)
	}
	names := strings.Join(ToolNames(), ",")
	for _, want := range []string{"desktop_observe", "desktop_act", "desktop_ping"} {
		if !strings.Contains(names, want) {
			t.Fatalf("tool %s missing in %s", want, names)
		}
	}
}
