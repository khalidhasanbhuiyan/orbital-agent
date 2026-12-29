package main

import (
	"os"
	"strings"
	"testing"
)

// v4: Edge --app restyle abandoned after repeated tiny-strip failures on
// the user's laptop. Native own HWND + WebView2 only; no Edge launch in
// the startup path, Bangla dialog if runtime missing.
func TestV4NativeWindowGuards(t *testing.T) {
	mainSrc, _ := os.ReadFile("main.go")
	for _, bad := range []string{"LaunchAppWindow", "browser-profile", "StylePillWindow(", "FallbackNormalWindow("} {
		if strings.Contains(string(mainSrc), bad) {
			t.Errorf("main.go still uses Edge restyle path %q", bad)
		}
	}
	win, _ := os.ReadFile("window_windows.go")
	for _, want := range []string{"go-webview2", "AdoptNativeWindow", "BigLogicalW", "webview2MissingDialog", "developer.microsoft.com/en-us/microsoft-edge/webview2", "WebView2 রানটাইম পাওয়া যায়নি"} {
		if !strings.Contains(string(win), want) {
			t.Errorf("window_windows.go missing %q", want)
		}
	}
	mgr, _ := os.ReadFile("internal/ui/manager_windows.go")
	for _, want := range []string{"func (m *Manager) AdoptNativeWindow", "native          bool", "never hunt for Edge"} {
		if !strings.Contains(string(mgr), want) {
			t.Errorf("manager_windows.go missing %q", want)
		}
	}
}
