package relay

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWSDrainsQueuedOnReconnect(t *testing.T) {
	srv := NewServer()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	tok := "orb_0123456789abcdef0123456789abcdef0123456789abcdef"
	room := RoomFor(tok)
	done := make(chan int, 1)
	go func() {
		req, _ := http.NewRequest("POST", ts.URL+"/mcp?room="+room, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			done <- 0
			return
		}
		done <- resp.StatusCode
	}()
	time.Sleep(300 * time.Millisecond)
	ws, err := dialWS(ts.URL, room, RelaySecret(tok))
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	_, msg, err := ws.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	var env Envelope
	if json.Unmarshal(msg, &env) != nil || env.ID == "" {
		t.Fatalf("drained %s", msg)
	}
	_ = ws.WriteText([]byte(`{"id":"` + env.ID + `","status":200,"body":"{}"}`))
	select {
	case code := <-done:
		if code != 200 {
			t.Fatalf("code %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no answer")
	}
}
