// OrbitalSetup: proper per-user Windows installer (v7.2).
// Install once -> permanent: %LOCALAPPDATA%\Programs\OrbitalAgent,
// Start Menu + Desktop shortcuts, optional autostart, uninstaller,
// update in place (same dir, in-app updater keeps working).
// Portable OrbitalAgent.exe remains available unchanged.
//
// Data persistence (v7.7): downloaded Local LLM models + engine
// (%LOCALAPPDATA%\Orbital\models|engine) and settings
// (%APPDATA%\OrbitalAgent) live OUTSIDE the install dir. Install,
// update and uninstall never delete them — a model downloaded
// once is auto-detected after reinstall, never re-downloaded.
// They are removed only on the user's explicit choice:
// /REMOVEDATA (or answering Yes to the separate delete-data
// question, which defaults to No).
package main

import (
	_ "embed"
	"fmt"
	"path/filepath"
	"strings"

	"orbital-agent/internal/config"
)

// payload.bin is replaced by build.sh with the real portable
// OrbitalAgent.exe before building OrbitalSetup.exe; the committed
// placeholder keeps `go vet/test` working from source.
//
//go:embed payload.bin
var payload []byte

const (
	AppName       = "Orbital Agent"
	ExeName       = "OrbitalAgent.exe"
	UninstallName = "Uninstall.exe"
	ShortcutName  = "Orbital Agent.lnk"
	RunValueName  = "OrbitalAgent"
	UninstallKey  = `Software\Microsoft\Windows\CurrentVersion\Uninstall\OrbitalAgent`
	RunKey        = `Software\Microsoft\Windows\CurrentVersion\Run`
)

func Version() string { return config.Version }

// InstallDir: per-user, no admin needed.
func InstallDir(localAppData string) string {
	return filepath.Join(localAppData, "Programs", "OrbitalAgent")
}

func StartMenuShortcut(appData string) string {
	return filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs", ShortcutName)
}

func DesktopShortcut(userProfile string) string {
	return filepath.Join(userProfile, "Desktop", ShortcutName)
}

type Options struct {
	Silent     bool
	Uninstall  bool
	RemoveData bool // explicit only: also delete models/engine/settings
	NoLaunch   bool
	Autostart  *bool // nil = ask (GUI) / default yes (silent)
	Desktop    *bool
	Dir        string // override install dir
}

func boolp(b bool) *bool { return &b }

// ParseArgs: /S silent, /AUTOSTART /NOAUTOSTART, /DESKTOP
// /NODESKTOP, /NOLAUNCH, /DIR=<path>, /UNINSTALL, /REMOVEDATA
// (uninstall only; explicit delete of models/engine/settings).
// Also --forms.
func ParseArgs(args []string) Options {
	var o Options
	for _, a := range args {
		low := strings.ToLower(strings.TrimSpace(a))
		low = strings.TrimPrefix(low, "--")
		low = strings.TrimPrefix(low, "/")
		switch {
		case low == "s" || low == "silent" || low == "quiet":
			o.Silent = true
		case low == "uninstall":
			o.Uninstall = true
		case low == "removedata" || low == "purgedata":
			o.RemoveData = true
		case low == "autostart":
			o.Autostart = boolp(true)
		case low == "noautostart":
			o.Autostart = boolp(false)
		case low == "desktop":
			o.Desktop = boolp(true)
		case low == "nodesktop":
			o.Desktop = boolp(false)
		case low == "nolaunch":
			o.NoLaunch = true
		case strings.HasPrefix(low, "dir="):
			o.Dir = a[strings.Index(a, "=")+1:]
		}
	}
	return o
}

func (o Options) wantAutostart() bool { return o.Autostart == nil || *o.Autostart }
func (o Options) wantDesktop() bool   { return o.Desktop == nil || *o.Desktop }

// ValidatePayload: real setup embeds the Windows exe (MZ, >1MB).
func ValidatePayload(b []byte) bool {
	return len(b) > 1<<20 && len(b) > 2 && b[0] == 'M' && b[1] == 'Z'
}

// RegistryValues for Add/Remove Programs (HKCU, per-user).
func RegistryValues(dir string) map[string]string {
	exe := filepath.Join(dir, ExeName)
	return map[string]string{
		"DisplayName":     AppName,
		"DisplayVersion":  Version(),
		"Publisher":       "Orbital",
		"InstallLocation": dir,
		"DisplayIcon":     exe,
		"UninstallString": `"` + filepath.Join(dir, UninstallName) + `" /UNINSTALL`,
	}
}

func AutostartCommand(dir string) string {
	return `"` + filepath.Join(dir, ExeName) + `"`
}

// ShortcutScript builds the PowerShell that creates one .lnk.
// Paths are single-quoted with ” escaping (no injection).
func ShortcutScript(lnkPath, target, workDir string) string {
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	return "$s=(New-Object -ComObject WScript.Shell).CreateShortcut(" + q(lnkPath) + ");" +
		"$s.TargetPath=" + q(target) + ";" +
		"$s.WorkingDirectory=" + q(workDir) + ";" +
		"$s.Description=" + q(AppName) + ";" +
		"$s.IconLocation=" + q(target) + ";" +
		"$s.Save()"
}

// Manifest describes the install for tests/docs: everything setup
// creates, so update-in-place and uninstall stay symmetric.
func Manifest(localAppData, appData, userProfile string) map[string]string {
	dir := InstallDir(localAppData)
	return map[string]string{
		"installDir":          dir,
		"exe":                 filepath.Join(dir, ExeName),
		"uninstaller":         filepath.Join(dir, UninstallName),
		"startMenu":           StartMenuShortcut(appData),
		"desktop":             DesktopShortcut(userProfile),
		"uninstallKey":        `HKCU\` + UninstallKey,
		"autostartKey":        `HKCU\` + RunKey + `\` + RunValueName,
		"autostartCmd":        AutostartCommand(dir),
		"uninstallString":     RegistryValues(dir)["UninstallString"],
		"version":             Version(),
		"modelsDir":           ModelsDir(localAppData),
		"engineDir":           EngineDir(localAppData),
		"configDir":           ConfigDir(appData),
		"dataKeptOnUninstall": "true", // unless explicit /REMOVEDATA
	}
}

// ValidateInstallDir rejects /DIR values that could break out of
// the uninstall self-delete command or wipe a broad location:
// quotes/cmd metacharacters, relative paths, drive roots and
// system folders are refused (v7.5 audit: uninstall cmd injection).
func ValidateInstallDir(dir string) error { _, err := CleanInstallDir(dir); return err }

func CleanInstallDir(dir string) (string, error) {
	d := strings.TrimSpace(dir)
	if d == "" {
		return "", fmt.Errorf("install folder is empty")
	}
	if strings.ContainsAny(d, "\"&|<>^%\r\n\x00") {
		return "", fmt.Errorf("install folder contains unsafe characters")
	}
	// Windows absolute: X:\... or \\server\share\...
	winAbs := len(d) >= 3 && ((d[0] >= 'A' && d[0] <= 'Z') || (d[0] >= 'a' && d[0] <= 'z')) && d[1] == ':' && (d[2] == '\\' || d[2] == '/')
	unc := strings.HasPrefix(d, `\\`)
	if !winAbs && !unc && !filepath.IsAbs(d) {
		return "", fmt.Errorf("install folder must be an absolute path")
	}
	// Lexical Windows clean (filepath.Clean is host-OS specific):
	// resolve . and .. so traversal cannot validate one path and
	// delete another.
	clean := cleanWinPath(d)
	parts := strings.FieldsFunc(clean, func(r rune) bool { return r == '\\' || r == '/' })
	// Require at least drive + 2 components (never a root/shallow dir).
	if len(parts) < 3 {
		return "", fmt.Errorf("install folder is too broad")
	}
	low := strings.ToLower(clean)
	for _, part := range parts {
		switch strings.ToLower(part) {
		case "windows", "program files", "program files (x86)", "programdata":
			return "", fmt.Errorf("install folder is a system location")
		}
	}
	if strings.Contains(low, `\users\public`) {
		return "", fmt.Errorf("install folder is a system location")
	}
	return clean, nil
}

// HasInstallMarker: uninstall may only recursively delete a dir
// that actually contains Orbital (never arbitrary /DIR).
func HasInstallMarker(dir string, exists func(string) bool) bool {
	return exists(filepath.Join(dir, ExeName)) || exists(filepath.Join(dir, UninstallName))
}

func cleanWinPath(d string) string {
	d = strings.ReplaceAll(d, "/", `\`)
	prefix := ""
	rest := d
	if strings.HasPrefix(d, `\\`) {
		prefix, rest = `\\`, strings.TrimPrefix(d, `\\`)
	} else if len(d) >= 2 && d[1] == ':' {
		prefix, rest = d[:2]+`\`, d[2:]
	}
	var out []string
	for _, part := range strings.Split(rest, `\`) {
		switch part {
		case "", ".":
		case "..":
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
		default:
			out = append(out, part)
		}
	}
	return prefix + strings.Join(out, `\`)
}

// --- Data persistence: models/engine/settings survive uninstall ---

// ModelsDir: canonical Local LLM model store (downloaded once).
func ModelsDir(localAppData string) string {
	return filepath.Join(localAppData, "Orbital", "models")
}

// EngineDir: extracted/downloaded llama.cpp engine, beside models.
func EngineDir(localAppData string) string {
	return filepath.Join(localAppData, "Orbital", "engine")
}

// ConfigDir: settings incl. the selected model file name.
func ConfigDir(appData string) string {
	return filepath.Join(appData, "OrbitalAgent")
}

// ProtectedDataDirs are never deleted by install/update/uninstall
// unless the user explicitly chooses RemoveData. Includes legacy
// locations discovery migrates models from.
func ProtectedDataDirs(localAppData, appData string) []string {
	var out []string
	add := func(root, name string) {
		if strings.TrimSpace(root) != "" {
			out = append(out, filepath.Join(root, name))
		}
	}
	add(localAppData, "Orbital")      // models + engine
	add(localAppData, "OrbitalAgent") // legacy data
	add(appData, "OrbitalAgent")      // config + voice
	add(appData, "Orbital")           // legacy models
	return out
}

// normWinPath: lexical Windows normalisation for comparisons
// (host filepath is Linux in tests, Windows in production).
func normWinPath(p string) string {
	return strings.ToLower(cleanWinPath(strings.TrimSpace(p)))
}

// PathWithinOrEqual: child == parent or child is under parent,
// compared as Windows paths (case-insensitive, \ separators).
func PathWithinOrEqual(child, parent string) bool {
	c, par := normWinPath(child), normWinPath(parent)
	if c == "" || par == "" {
		return false
	}
	return c == par || strings.HasPrefix(c, par+`\`)
}

// PathsOverlap: either path contains the other. An install dir
// overlapping a protected data dir would make the uninstaller's
// recursive delete wipe downloaded models/settings.
func PathsOverlap(a, b string) bool {
	return PathWithinOrEqual(a, b) || PathWithinOrEqual(b, a)
}

// ValidateInstallDirAgainst rejects an install dir that overlaps
// protected data (equal, ancestor or descendant), so uninstall
// can never recursively delete models/engine/settings by accident
// (e.g. /DIR=%LOCALAPPDATA%\Orbital or /DIR=%LOCALAPPDATA%).
func ValidateInstallDirAgainst(dir string, protected []string) error {
	clean, err := CleanInstallDir(dir)
	if err != nil {
		return err
	}
	for _, p := range protected {
		if PathsOverlap(clean, p) {
			return fmt.Errorf("install folder %s overlaps Orbital data (downloaded models/settings); choose a different folder", clean)
		}
	}
	return nil
}

// UninstallPlan is the pure deletion plan: by default ONLY the
// install dir. Protected data dirs are added only when removeData
// is the user's explicit choice. If the install dir overlaps
// protected data (legacy/manual install) and removeData is false,
// it refuses rather than wiping models/settings.
func UninstallPlan(dir, localAppData, appData string, removeData bool) ([]string, error) {
	clean, err := CleanInstallDir(dir)
	if err != nil {
		return nil, err
	}
	protected := ProtectedDataDirs(localAppData, appData)
	if !removeData {
		for _, p := range protected {
			if PathsOverlap(clean, p) {
				return nil, fmt.Errorf("install folder overlaps Orbital data (downloaded models/settings), so automatic removal would delete them; keep the data by removing OrbitalAgent.exe manually, or re-run uninstall with /REMOVEDATA to delete everything")
			}
		}
		return []string{clean}, nil
	}
	plan := []string{clean}
	for _, p := range protected {
		covered := false
		for _, q := range plan {
			if PathWithinOrEqual(p, q) {
				covered = true
			}
		}
		if !covered {
			// Only ever delete the exact computed data dirs, and
			// only when they are deep enough to be Orbital-owned.
			if _, err := CleanInstallDir(p); err == nil {
				plan = append(plan, cleanWinPath(p))
			}
		}
	}
	return plan, nil
}
