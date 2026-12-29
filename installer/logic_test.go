package main

import (
	"strings"
	"testing"
)

// v7.2 installer manifest: permanent per-user install, shortcuts,
// autostart, uninstaller, update-in-place dir.
func TestInstallerManifest(t *testing.T) {
	m := Manifest(`C:\Users\u\AppData\Local`, `C:\Users\u\AppData\Roaming`, `C:\Users\u`)
	// filepath uses host separators; check suffixes semantically.
	join := func(parts ...string) string { return strings.Join(parts, "/") }
	_ = join
	if !strings.HasSuffix(strings.ReplaceAll(m["installDir"], `\`, "/"), "Programs/OrbitalAgent") {
		t.Errorf("installDir %q", m["installDir"])
	}
	if !strings.HasSuffix(m["exe"], ExeName) || !strings.HasSuffix(m["uninstaller"], UninstallName) {
		t.Errorf("exe/uninstaller %q %q", m["exe"], m["uninstaller"])
	}
	if !strings.Contains(strings.ReplaceAll(m["startMenu"], `\`, "/"), "Start Menu/Programs/"+ShortcutName) {
		t.Errorf("startMenu %q", m["startMenu"])
	}
	if !strings.Contains(strings.ReplaceAll(m["desktop"], `\`, "/"), "Desktop/"+ShortcutName) {
		t.Errorf("desktop %q", m["desktop"])
	}
	if !strings.Contains(m["uninstallString"], UninstallName) ||
		!strings.Contains(m["uninstallString"], "/UNINSTALL") {
		t.Errorf("uninstallString %q", m["uninstallString"])
	}
	if !strings.Contains(m["autostartCmd"], ExeName) || m["version"] != Version() {
		t.Errorf("autostart/version %q %q", m["autostartCmd"], m["version"])
	}
	rv := RegistryValues(m["installDir"])
	for _, k := range []string{"DisplayName", "DisplayVersion", "InstallLocation", "UninstallString", "DisplayIcon"} {
		if rv[k] == "" {
			t.Errorf("registry %s empty", k)
		}
	}
}

func TestInstallerArgsAndPayload(t *testing.T) {
	o := ParseArgs([]string{"/S", "/NOAUTOSTART", "/DESKTOP", "/NOLAUNCH"})
	if !o.Silent || o.wantAutostart() || !o.wantDesktop() || !o.NoLaunch {
		t.Fatalf("args %+v", o)
	}
	o = ParseArgs([]string{"--uninstall", "--silent"})
	if !o.Uninstall || !o.Silent {
		t.Fatalf("uninstall args %+v", o)
	}
	o = ParseArgs(nil)
	if !o.wantAutostart() || !o.wantDesktop() {
		t.Fatal("defaults: autostart+desktop yes")
	}
	if ValidatePayload(payload) {
		t.Fatal("source placeholder payload must not validate as real exe")
	}
	if !ValidatePayload(append([]byte{'M', 'Z'}, make([]byte, 1<<20)...)) {
		t.Fatal("MZ >1MB payload must validate")
	}
	// Shortcut script escaping: single quote doubled, no break-out.
	s := ShortcutScript(`C:\a'b\Orbital Agent.lnk`, `C:\x\OrbitalAgent.exe`, `C:\x`)
	if !strings.Contains(s, `'C:\a''b\Orbital Agent.lnk'`) || !strings.Contains(s, "CreateShortcut") {
		t.Errorf("shortcut script %q", s)
	}
}
