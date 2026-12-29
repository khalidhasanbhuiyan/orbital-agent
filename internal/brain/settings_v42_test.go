package brain

import "testing"

// Photo bug: "open windows settings" listed windows instead of opening
// Settings. Open-app intent must win; bare "open windows" still lists.
func TestOpenWindowsSettingsLaunchesSettings(t *testing.T) {
	for _, in := range []string{"open windows settings", "open settings", "windows settings kholo", "settings kholo"} {
		steps := Plan(in)
		if len(steps) != 1 || steps[0].Action != "open" || steps[0].Target != "settings" {
			t.Fatalf("%q -> %+v, want open settings", in, steps)
		}
	}
	steps := Plan("open windows")
	if len(steps) != 1 || steps[0].Action != "windows" {
		t.Fatalf("bare open windows -> %+v, want list", steps)
	}
}
