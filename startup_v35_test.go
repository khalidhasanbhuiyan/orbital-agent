package main

import (
	"os"
	"strings"
	"testing"
)

func TestV35BlankWindowGuards(t *testing.T) {
	checks := map[string][]string{
		"internal/ui/layout.go":          {"PillLogicalW     = 288", "ExpandedLogicalH = 440"},
		"internal/web/static/index.html": {"bootBanner", "dragHandle"},
		"internal/web/static/app.js":     {"bootBanner", "i<6"},
		"internal/ui/manager_windows.go": {"ResetPosition", "menuReset"},
		"main.go":                        {"real UI heartbeat"},
	}
	for f, subs := range checks {
		b, _ := os.ReadFile(f)
		for _, s := range subs {
			if !strings.Contains(string(b), s) {
				t.Errorf("%s missing %q", f, s)
			}
		}
	}
}
