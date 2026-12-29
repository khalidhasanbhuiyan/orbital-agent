package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"orbital-agent/internal/brain"
	"orbital-agent/internal/security"
)

// v7.3 chat history delete: small button beside -/square toggle,
// confirm in UI, POST /api/chat/clear wipes stored engine history
// + undelivered replies; pending Muse commands (live work) stay.
func TestV73ChatHistoryClear(t *testing.T) {
	htmlB, _ := os.ReadFile("internal/web/static/index.html")
	jsB, _ := os.ReadFile("internal/web/static/app.js")
	html, js := string(htmlB), string(jsB)
	clearAt := strings.Index(html, `id="btnChatHistoryClear"`)
	toggleAt := strings.Index(html, `id="btnChatHistoryToggle"`)
	if clearAt < 0 || toggleAt < 0 || clearAt > toggleAt {
		t.Fatal("small delete button must sit beside (before) the -/square toggle")
	}
	if !strings.Contains(js, `$("btnChatHistoryClear").addEventListener("click", clearChatHistory)`) ||
		!strings.Contains(js, `confirmDialog({ message: t("chat_history_clear_confirm"), tier: 3,`) ||
		!strings.Contains(js, `api("/api/chat/clear", "POST", {})`) ||
		!strings.Contains(js, `$("chatStream").replaceChildren()`) {
		t.Fatal("clear button must confirm, call API, and empty the UI stream")
	}

	a, h := testApp(t)
	cookie, csrf := login(t, a, h)
	// Seed stored history + an undelivered reply + a pending command.
	a.eng.Process("hi", brain.ProcessOptions{Language: "en"})
	if len(a.eng.History()) == 0 {
		t.Fatal("seed: engine history empty")
	}
	if _, _, ok := a.queueMuseCommand("what can you do?", false); !ok {
		t.Fatal("seed: queue failed")
	}
	a.museMu.Lock()
	a.museReplies = append(a.museReplies, museReply{Text: "old reply"})
	a.museMu.Unlock()

	post := func(method string) int {
		req := httptest.NewRequest(method, "http://127.0.0.1:47891/api/chat/clear",
			strings.NewReader("{}"))
		req.Host = "127.0.0.1:47891"
		req.AddCookie(&http.Cookie{Name: security.CookieName, Value: cookie})
		req.Header.Set("X-Orbital-CSRF", csrf)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := post("GET"); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET clear = %d want 405", code)
	}
	if code := post("POST"); code != 200 {
		t.Fatalf("POST clear = %d want 200", code)
	}
	if len(a.eng.History()) != 0 {
		t.Fatalf("stored history not cleared: %+v", a.eng.History())
	}
	if got := a.drainMuseReplies(); len(got) != 0 {
		t.Fatalf("undelivered replies not cleared: %+v", got)
	}
	if pending := a.musePendingInfo(); len(pending) != 1 {
		t.Fatalf("pending Muse command is live work, must stay: %+v", pending)
	}
}
