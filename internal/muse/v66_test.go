package muse

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"orbital-agent/internal/config"
	"orbital-agent/internal/security"
)

// v6.6 live tunnel failures: desktop_observe IncompleteRead (~7.7KB of
// ~10.5KB) and desktop_status "connection closed, no response" twice.
// These tests speak raw TCP like cloudflared does and read slowly in
// small chunks, so any framing/truncation bug shows up as a short body.

func v66Server(t *testing.T, mutate func(*Server)) (*httptest.Server, string) {
	t.Helper()
	store := config.NewStoreAt(t.TempDir())
	_, _ = store.Update(func(c *config.Config) { c.MuseEnabled = true })
	s := &Server{Store: store, Approvals: security.NewApprovals(),
		Token: func() string { return "tok" }}
	if mutate != nil {
		mutate(s)
	}
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	return ts, strings.TrimPrefix(ts.URL, "http://")
}

// rawPost sends one HTTP request over a bare socket (optionally with
// trailing unread bytes after the JSON body, as a tunnel/client may add)
// and reads the whole response slowly, 1KB at a time.
func rawPost(t *testing.T, addr, path, token, body, trailing string) (int, http.Header, []byte) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	payload := body + trailing
	fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nAuthorization: Bearer %s\r\nContent-Length: %d\r\n\r\n%s",
		path, addr, token, len(payload), payload)
	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("no response at all (closed empty): %v", err)
	}
	var status int
	if _, err := fmt.Sscanf(statusLine, "HTTP/1.1 %d", &status); err != nil {
		t.Fatalf("bad status line %q", statusLine)
	}
	hdr := http.Header{}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("headers truncated: %v", err)
		}
		if line == "\r\n" {
			break
		}
		k, v, _ := strings.Cut(strings.TrimRight(line, "\r\n"), ":")
		hdr.Add(strings.TrimSpace(k), strings.TrimSpace(v))
	}
	// Slow tunnel-like reader: tiny chunks with pauses.
	var got []byte
	buf := make([]byte, 1024)
	for {
		n, err := br.Read(buf)
		got = append(got, buf[:n]...)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("body read cut at %d bytes: %v", len(got), err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	return status, hdr, got
}

func checkFraming(t *testing.T, hdr http.Header, body []byte) {
	t.Helper()
	if te := hdr.Get("Transfer-Encoding"); te != "" {
		t.Fatalf("chunked response must never happen, TE=%q", te)
	}
	cl, err := strconv.Atoi(hdr.Get("Content-Length"))
	if err != nil {
		t.Fatalf("missing/invalid Content-Length %q", hdr.Get("Content-Length"))
	}
	if cl != len(body) {
		t.Fatalf("Content-Length %d != body %d bytes (truncation)", cl, len(body))
	}
	if !strings.EqualFold(hdr.Get("Connection"), "close") {
		t.Fatalf("Connection=%q want close", hdr.Get("Connection"))
	}
}

func toolBody(name string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":{}}}`, name)
}

func TestV66RawTunnelFraming(t *testing.T) {
	ts, addr := v66Server(t, nil)
	_ = ts
	for _, name := range []string{"desktop_ping", "desktop_status", "list_windows", "desktop_observe", "orbital_next_command"} {
		status, hdr, body := rawPost(t, addr, "/mcp", "tok", toolBody(name), "")
		if status != 200 {
			t.Fatalf("%s status %d body %s", name, status, body)
		}
		checkFraming(t, hdr, body)
		var v map[string]any
		if err := json.Unmarshal(body, &v); err != nil {
			t.Fatalf("%s incomplete JSON (%d bytes): %v", name, len(body), err)
		}
	}
	// tools/list is the largest routine reply; read it slowly too.
	status, hdr, body := rawPost(t, addr, "/mcp", "tok",
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, "")
	if status != 200 || len(body) < 4000 {
		t.Fatalf("tools/list status %d len %d", status, len(body))
	}
	checkFraming(t, hdr, body)
}

func TestV66TrailingUnreadBodyNoTruncation(t *testing.T) {
	_, addr := v66Server(t, nil)
	// Trailing bytes after the JSON: if the server leaves them unread and
	// closes, RST can discard the response. Full body must still arrive.
	for _, trailing := range []string{"\n", "\r\n\r\n", strings.Repeat(" ", 4096)} {
		status, hdr, body := rawPost(t, addr, "/mcp", "tok", toolBody("desktop_status"), trailing)
		if status != 200 {
			t.Fatalf("trailing %q status %d", trailing[:min(4, len(trailing))], status)
		}
		checkFraming(t, hdr, body)
		if !strings.Contains(string(body), "version") {
			t.Fatalf("status body incomplete: %s", body)
		}
	}
}

func TestV66ErrorPathsFramed(t *testing.T) {
	_, addr := v66Server(t, nil)
	// 401: previously WriteHeader ran before Content-Length was set, so
	// the length was dropped and the reply went chunked.
	status, hdr, body := rawPost(t, addr, "/mcp", "wrong", toolBody("desktop_ping"), "")
	if status != 401 {
		t.Fatalf("status %d want 401", status)
	}
	checkFraming(t, hdr, body)
	// Bad JSON -> framed 400.
	status, hdr, body = rawPost(t, addr, "/mcp", "tok", "{nope", "")
	if status != 400 {
		t.Fatalf("status %d want 400", status)
	}
	checkFraming(t, hdr, body)
}

func TestV66StatusPanicNeverCloses(t *testing.T) {
	_, addr := v66Server(t, func(s *Server) {
		s.Status = func() map[string]any { panic("tunnel status boom") }
	})
	status, hdr, body := rawPost(t, addr, "/mcp", "tok", toolBody("desktop_status"), "")
	if status != 200 {
		t.Fatalf("status %d body %s", status, body)
	}
	checkFraming(t, hdr, body)
	if !strings.Contains(string(body), "version") || !strings.Contains(string(body), "statusError") {
		t.Fatalf("partial status expected, got %s", body)
	}
}

func TestV66ToolPanicReturnsErrorNotClose(t *testing.T) {
	_, addr := v66Server(t, func(s *Server) {
		s.NextCommand = func() string { panic("queue boom") }
	})
	status, hdr, body := rawPost(t, addr, "/mcp", "tok", toolBody("orbital_next_command"), "")
	if status != 500 {
		t.Fatalf("status %d body %s", status, body)
	}
	checkFraming(t, hdr, body)
	if !strings.Contains(string(body), "-32603") {
		t.Fatalf("JSON-RPC error expected, got %s", body)
	}
	// Server still alive for the next request on a fresh connection.
	status, _, body = rawPost(t, addr, "/mcp", "tok", toolBody("desktop_ping"), "")
	if status != 200 || !strings.Contains(string(body), "orbital-ok") {
		t.Fatalf("after panic ping status %d body %s", status, body)
	}
}

func TestV66DoubleWriteGuard(t *testing.T) {
	rec := httptest.NewRecorder()
	rw := &rpcWriter{ResponseWriter: rec}
	writeRPC(rw, 200, map[string]any{"a": 1})
	writeRPC(rw, 500, map[string]any{"b": 2}) // must be swallowed
	if rec.Code != 200 || rec.Body.String() != `{"a":1}` {
		t.Fatalf("double write leaked: code %d body %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Length") != "7" {
		t.Fatalf("CL %q", rec.Header().Get("Content-Length"))
	}
}

func TestV66ObserveBudgetUnchanged(t *testing.T) {
	if ObserveJPEGBytes > 9_000 {
		t.Fatalf("observe JPEG budget grew to %d", ObserveJPEGBytes)
	}
}
