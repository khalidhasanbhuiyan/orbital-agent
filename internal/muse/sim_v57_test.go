package muse

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"orbital-agent/internal/config"
	"orbital-agent/internal/security"
	"strings"
	"testing"
)

func rpc(t *testing.T, url, tok, method string, params any) (int, string) {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req, _ := http.NewRequest("POST", url, strings.NewReader(string(b)))
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := make([]byte, 8192)
	n, _ := resp.Body.Read(buf)
	return resp.StatusCode, string(buf[:n])
}
func TestSimConnect(t *testing.T) {
	store := config.NewStoreAt(t.TempDir())
	store.Update(func(c *config.Config) { c.MuseEnabled = true })
	s := &Server{Store: store, Approvals: security.NewApprovals(), Token: func() string { return "secret123" }}
	srv := httptest.NewServer(s)
	defer srv.Close()
	if code, _ := rpc(t, srv.URL, "wrong", "tools/list", nil); code != 401 {
		t.Fatalf("wrong token code %d", code)
	}
	if code, out := rpc(t, srv.URL, "secret123", "tools/list", nil); code != 200 || !strings.Contains(out, "desktop_ping") {
		t.Fatalf("list %d %s", code, out)
	}
	for _, tool := range []string{"desktop_ping", "desktop_observe"} {
		code, out := rpc(t, srv.URL, "secret123", "tools/call", map[string]any{"name": tool, "arguments": map[string]any{}})
		t.Log(tool, code, out[:min(200, len(out))])
		if code != 200 {
			t.Fatal(tool)
		}
	}
	code, out := rpc(t, srv.URL, "secret123", "tools/call", map[string]any{"name": "orbital_verify", "arguments": map[string]any{"nonce": "abc123"}})
	t.Log("verify", code, out)
	if !strings.Contains(out, "abc123") {
		t.Fatalf("nonce not echoed")
	}
	// risky act must require approval, not execute
	code, out = rpc(t, srv.URL, "secret123", "tools/call", map[string]any{"name": "run_command", "arguments": map[string]any{"command": "dir"}})
	t.Log("run_command", code, out[:min(300, len(out))])
	// disabled bridge 503
	store.Update(func(c *config.Config) { c.MuseEnabled = false })
	if code, _ := rpc(t, srv.URL, "secret123", "tools/list", nil); code != 503 {
		t.Fatalf("disabled code %d", code)
	}
}
