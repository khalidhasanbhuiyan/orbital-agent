package whisper

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Bundled reports whether this build carries the voice engine.
// The model is NOT bundled: it lives in AppData, downloaded once and
// preserved across exe updates so updates stay small.
func Bundled() bool { return len(bundledEngineZip) > 0 }

func hashBytes(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// EnsureBundled extracts the in-exe engine on first run (or repairs a
// missing engine). The model component in AppData is untouched here:
// an existing verified model is kept as-is across updates. Idempotent.
func (m *Manager) EnsureBundled() error {
	if !Bundled() {
		return nil
	}
	m.bundledMu.Lock()
	defer m.bundledMu.Unlock()
	if m.bundledDone && m.engineReady() {
		return nil
	}
	if int64(len(bundledEngineZip)) != engineSize ||
		!strings.EqualFold(hashBytes(bundledEngineZip), engineSHA256) {
		return errors.New("bundled voice engine failed verification")
	}
	if err := os.MkdirAll(m.modelsDir(), 0o755); err != nil {
		return errors.New("could not create the voice model folder")
	}
	hideFolder(m.rootDir())
	if !m.engineReady() {
		zipPath := filepath.Join(m.rootDir(), engineZipName)
		if err := writeFileAtomic(zipPath, bundledEngineZip); err != nil {
			return err
		}
		if err := extractEngineZip(zipPath, m.rootDir()); err != nil {
			return err
		}
		_ = os.Remove(zipPath)
		if !m.engineReady() {
			return errors.New("bundled voice engine install failed")
		}
	}
	m.bundledDone = true
	return nil
}

func writeFileAtomic(dest string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return errors.New("could not create the voice folder")
	}
	tmp := dest + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return errors.New("could not write the bundled voice file")
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return errors.New("could not write the bundled voice file")
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return errors.New("could not write the bundled voice file")
	}
	_ = os.Remove(dest) // Windows rename cannot overwrite.
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return errors.New("could not install the bundled voice file")
	}
	return nil
}

// DiagnosticsText is the one-tap copy block: state only, no audio/text,
// no download addresses, no tokens.
func (m *Manager) DiagnosticsText() string {
	st := m.Status()
	var b bytes.Buffer
	b.WriteString("Orbital voice diagnostics\n")
	for _, k := range []string{"bundled", "engineReady", "ready", "selected",
		"modelVerified", "verifying", "repairNeeded", "smokeOk", "smokeChecked",
		"engineVersion"} {
		b.WriteString(k + "=")
		switch v := st[k].(type) {
		case bool:
			if v {
				b.WriteString("true")
			} else {
				b.WriteString("false")
			}
		case string:
			b.WriteString(v)
		}
		b.WriteString("\n")
	}
	if d := m.LastDiag(); len(d) > 0 {
		b.WriteString("lastDiag:")
		for _, k := range []string{"engine", "model", "lang", "result",
			"seconds", "peak", "rms", "whisperError"} {
			if v, ok := d[k]; ok {
				b.WriteString(" " + k + "=")
				switch t := v.(type) {
				case string:
					b.WriteString(t)
				case float64:
					b.WriteString(strings.TrimRight(strings.TrimRight(
						formatFloat(t), "0"), "."))
				case bool:
					if t {
						b.WriteString("true")
					} else {
						b.WriteString("false")
					}
				}
			}
		}
		b.WriteString("\n")
	}
	return b.String()
}

func formatFloat(f float64) string {
	return strconv.FormatFloat(f, 'f', 4, 64)
}
