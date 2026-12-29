package main

import "testing"

func TestValidateInstallDirV75(t *testing.T) {
	bad := []string{`C:\Orbital"&calc&"`, `C:\Orbital%PATH%`, `relative\Orbital`, `C:\`,
		`C:\Windows\OrbitalX`, `C:\Program Files\OrbitalAgent`, ""}
	for _, d := range bad {
		if err := ValidateInstallDir(d); err == nil {
			t.Errorf("must reject %q", d)
		}
	}
	clean, err := CleanInstallDir(`C:\Users\me\AppData\Local\Programs\OrbitalAgent\..\OrbitalAgent`)
	if err != nil || clean != `C:\Users\me\AppData\Local\Programs\OrbitalAgent` {
		t.Fatalf("clean %q %v", clean, err)
	}
	if HasInstallMarker(`C:\Users\me\Documents\Foo`, func(string) bool { return false }) {
		t.Fatal("marker required")
	}
}
