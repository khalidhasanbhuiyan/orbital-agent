package muse

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"orbital-agent/internal/config"
	"orbital-agent/internal/security"
)

// v5.8: MCP responses carry Content-Length (no chunked truncation
// through tunnels) and orbital_next_command pops the Muse queue.
func TestV58ContentLengthAndNextCommand(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	store := config.NewStoreAt(t.TempDir())
	_, _ = store.Update(func(c *config.Config) { c.MuseEnabled = true })
	queue := []string{"notepad kholo"}
	calls := 0
	s := &Server{Store: store, Approvals: security.NewApprovals(),
		Token:  func() string { return "tok" },
		OnCall: func(string) { calls++ }, Reply: func(text string, speak bool, commandID string) { queue = append(queue, text) },
		NextCommand: func() string {
			if len(queue) == 0 {
				return ""
			}
			cmd := queue[0]
			queue = queue[1:]
			return cmd
		}}
	srv := httptest.NewServer(s)
	defer srv.Close()
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"desktop_observe","arguments":{}}}`
	req, _ := http.NewRequest("POST", srv.URL, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer tok")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.Header.Get("Content-Length") != strconv.Itoa(len(data)) {
		t.Fatalf("Content-Length %q vs body %d", resp.Header.Get("Content-Length"), len(data))
	}
	if len(data) > 16_384 {
		t.Fatalf("observe response too large for tunnel: %d", len(data))
	}
	code, out := rpc(t, srv.URL, "tok", "tools/call",
		map[string]any{"name": "orbital_next_command", "arguments": map[string]any{}})
	if code != 200 || !strings.Contains(out, "notepad kholo") {
		t.Fatalf("next command %d %s", code, out)
	}
	code, out = rpc(t, srv.URL, "tok", "tools/call",
		map[string]any{"name": "orbital_reply", "arguments": map[string]any{"text": "Ami Orbital.", "speak": true}})
	if code != 200 || !strings.Contains(out, "Reply shown") || len(queue) != 1 || queue[0] != "Ami Orbital." {
		t.Fatalf("orbital_reply %d %s q=%v", code, out, queue)
	}
	if !strings.Contains(SetupPrompt("https://x/mcp", "t"), "orbital_reply") {
		t.Fatal("setup prompt must instruct orbital_reply as Orbital")
	}
	if calls < 2 {
		t.Fatalf("OnCall not fired: %d", calls)
	}
}
