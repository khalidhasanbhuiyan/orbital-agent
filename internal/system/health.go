package system

import (
	"os"
	"path/filepath"
	"strings"

	"orbital-agent/internal/config"
)

// Post-update health marker (v7.21.9): lives in Application
// Support (config.HealthyMarkerPath), never beside the
// executable. On Mac the executable is inside the signed
// Orbital.app bundle — writing Orbital.healthy beside it broke
// the bundle signature seal. The marker records the version
// that proved healthy; a marker from another version does not
// authorize deleting the rollback .old.

func writeHealthyMarker() error {
	path := config.HealthyMarkerPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(config.Version+"\nok\n"), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func healthyMarkerVersion() string {
	b, err := os.ReadFile(config.HealthyMarkerPath())
	if err != nil {
		return ""
	}
	v, _, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
	return strings.TrimSpace(v)
}

// CleanupOldBinary deletes the pre-update .old ONLY after this
// exact version has proven healthy (marker in Application
// Support). A build that crashes on startup leaves .old in
// place for manual rollback.
func CleanupOldBinary() {
	if healthyMarkerVersion() != config.Version {
		return
	}
	if exe, err := os.Executable(); err == nil {
		_ = os.Remove(exe + ".old")
	}
}

// MarkHealthyAndCleanupOld: called once server+UI are up.
// Writes the Application Support marker (with version) first,
// only then deletes .old. Nothing is written inside the .app
// bundle.
func MarkHealthyAndCleanupOld() {
	if err := writeHealthyMarker(); err != nil {
		return
	}
	if exe, err := os.Executable(); err == nil {
		_ = os.Remove(exe + ".old")
	}
}
