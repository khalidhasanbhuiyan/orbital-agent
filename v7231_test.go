package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

// v7.23.2: big mode was unreachable — JS checked "win32" while Go
// bootstrap sends runtime.GOOS "windows". Guard the contract.
func TestV7231PlatformContractAndStaleQueue(t *testing.T) {
	js, err := os.ReadFile("internal/web/static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(js), `"win32"`) {
		t.Fatal("app.js still checks win32; Go sends windows")
	}
	if !strings.Contains(string(js), `state.platform === "windows"`) {
		t.Fatal("app.js missing windows platform gate")
	}
	win, _ := os.ReadFile("internal/ui/manager_windows.go")
	if !strings.Contains(string(win), "NewPillMachine(PillBig)") {
		t.Fatal("Windows must open in big full window")
	}
	// Stale queue expiry.
	a := &app{museQueuePath: t.TempDir() + "/q.json"}
	a.museQueueLoaded = true
	a.museQueue = []museQueuedCommand{
		{ID: "old", Text: "x", QueuedAt: time.Now().Add(-28 * time.Hour).UnixNano()},
		{ID: "new", Text: "y", QueuedAt: time.Now().UnixNano()},
	}
	a.pruneStaleMuseQueueLocked()
	if len(a.museQueue) != 1 || a.museQueue[0].ID != "new" {
		t.Fatalf("stale prune = %+v", a.museQueue)
	}
}
