//go:build darwin

package system

import (
	"context"
	"fmt"
	"image"
	_ "image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"orbital-agent/internal/security"
)

// macOS native implementation (Orbital for MacBook v1.0, same backend/brain
// as Windows v7.18). Real control via built-in macOS tools only:
// screencapture (Screen Recording permission), osascript/System Events
// (Accessibility permission), open, pbcopy/pbpaste, pmset/sysctl.
// No third-party install, no API key.

func Init() {}

// macPasteFocus: frontmost app + whether the focused element is a
// secure (password) text field, via System Events/Accessibility.
func macPasteFocus() PasteFocus {
	app, _ := osa(`tell application "System Events" to get name of first application process whose frontmost is true`)
	role, _ := osa(`tell application "System Events" to get role of (value of attribute "AXFocusedUIElement" of (first application process whose frontmost is true))`)
	return PasteFocus{
		App:        app,
		IsPassword: strings.Contains(role, "AXSecureTextField"),
		IsOrbital:  strings.Contains(strings.ToLower(app), "orbital"),
	}
}

func LaunchAppWindow(url, profileDir string) (string, uint32, error) {
	if profileDir != "" {
		_ = os.MkdirAll(profileDir, 0o700)
	}
	_ = exec.Command("open", url).Start()
	return "default", 0, nil
}

func ShowErrorDialog(title, msg string) {
	script := fmt.Sprintf("display dialog %s with title %s buttons {\"OK\"} default button \"OK\"", osaQuote(msg), osaQuote(title))
	_ = exec.Command("osascript", "-e", script).Start()
}

func osaQuote(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "\"", "\\\"")
	s = strings.ReplaceAll(s, "\n", " ")
	return "\"" + s + "\""
}

func osa(script string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "osascript", "-e", script).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func captureImage(maxWidth int) (*image.RGBA, int, int, bool, error) {
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("orbital-cap-%d.png", time.Now().UnixNano()))
	defer os.Remove(tmp)
	// Preflight gate: never call capture when Screen Recording is
	// missing for the capture identity — that is what made macOS
	// prompt on every connect verify despite the toggle being ON
	// for a different process. Fail with a clear diagnostic.
	pf, helper, herr := helperPreflight()
	if herr != nil {
		// Compile/transport/preflight failure: distinct code,
		// never reported as permission missing, never capture.
		return nil, 0, 0, false, herr
	}
	if !pf.Screen {
		return nil, 0, 0, false, captureErr(ErrScreenPermission,
			"screen permission missing for capture identity %s (helper %s): turn ON Orbital in System Settings > Privacy & Security > Screen & System Audio Recording, then Re-check in Orbital", CaptureIdentity, helper)
	}
	if err := captureViaHelper(tmp); err != nil {
		return nil, 0, 0, false, err
	}
	f, err := os.Open(tmp)
	if err != nil {
		return nil, 0, 0, false, err
	}
	defer f.Close()
	src, _, err := image.Decode(f)
	if err != nil {
		return nil, 0, 0, false, err
	}
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	w, h := sw, sh
	if maxWidth > 0 && w > maxWidth {
		h = h * maxWidth / w
		w = maxWidth
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		sy := b.Min.Y + y*sh/h
		for x := 0; x < w; x++ {
			img.Set(x, y, src.At(b.Min.X+x*sw/w, sy))
		}
	}
	return img, sw, sh, false, nil
}

func captureScreenRaw(maxWidth, quality int) (*ScreenFrame, error) {
	img, sw, sh, simulated, err := captureImage(maxWidth)
	if err != nil {
		return nil, err
	}
	jpg, err := encodeJPEG(img, quality)
	if err != nil {
		return nil, err
	}
	return &ScreenFrame{JPEG: jpg, Width: img.Bounds().Dx(), Height: img.Bounds().Dy(),
		SourceWidth: sw, SourceHeight: sh, CapturedAt: time.Now(), Simulated: simulated}, nil
}

func VisibleWindowRects() []WindowRect { return nil }

func screenSize() (int, int) {
	out, err := osa(`tell application "Finder" to get bounds of window of desktop`)
	if err == nil {
		parts := strings.Split(out, ",")
		if len(parts) == 4 {
			w, _ := strconv.Atoi(strings.TrimSpace(parts[2]))
			h, _ := strconv.Atoi(strings.TrimSpace(parts[3]))
			if w > 0 && h > 0 {
				return w, h
			}
		}
	}
	return 1440, 900
}

func GetStats() SystemStats {
	host, _ := os.Hostname()
	sw, sh := screenSize()
	st := SystemStats{OS: "macos", Arch: runtime.GOARCH, Hostname: host, CPUCount: runtime.NumCPU(),
		BatteryPercent: -1, ScreenWidth: sw, ScreenHeight: sh, ControlsLive: true,
		Timestamp: time.Now().Format(time.RFC3339)}
	if out, err := exec.Command("sysctl", "-n", "hw.memsize").Output(); err == nil {
		if v, err := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64); err == nil {
			st.MemoryTotalMB = v / 1024 / 1024
		}
	}
	if out, err := exec.Command("vm_stat").Output(); err == nil && st.MemoryTotalMB > 0 {
		var free, inactive, speculative uint64
		page := uint64(4096)
		for _, line := range strings.Split(string(out), "\n") {
			f := strings.Fields(strings.TrimSuffix(line, "."))
			if len(f) < 2 {
				continue
			}
			n, _ := strconv.ParseUint(f[len(f)-1], 10, 64)
			switch {
			case strings.HasPrefix(line, "Pages free"):
				free = n
			case strings.HasPrefix(line, "Pages inactive"):
				inactive = n
			case strings.HasPrefix(line, "Pages speculative"):
				speculative = n
			case strings.Contains(line, "page size of"):
				if p, err := strconv.ParseUint(f[len(f)-2], 10, 64); err == nil && p > 0 {
					page = p
				}
			}
		}
		availMB := (free + inactive + speculative) * page / 1024 / 1024
		if availMB < st.MemoryTotalMB {
			st.MemoryUsedMB = st.MemoryTotalMB - availMB
			st.MemoryPercent = float64(st.MemoryUsedMB) * 100 / float64(st.MemoryTotalMB)
		}
	}
	if out, err := exec.Command("pmset", "-g", "batt").Output(); err == nil {
		s := string(out)
		if i := strings.Index(s, "%"); i > 0 {
			j := i - 1
			for j >= 0 && s[j] >= '0' && s[j] <= '9' {
				j--
			}
			if v, err := strconv.Atoi(s[j+1 : i]); err == nil {
				st.BatteryPercent = v
			}
		}
		st.Charging = strings.Contains(s, "AC Power") || strings.Contains(s, "charging")
	}
	if out, err := osa(`tell application "System Events" to get name of first application process whose frontmost is true`); err == nil {
		st.ActiveWindow = out
	}
	if out, err := osa(`tell application "System Events" to get (item 1 of (get position of mouse)) & "," & (item 2 of (get position of mouse))`); err == nil {
		// mouse position via System Events is unavailable on some versions; ignore errors
		_ = out
	}
	return st
}

func ListWindows() []WindowInfo {
	out, err := osa(`set AppleScript's text item delimiters to linefeed
tell application "System Events"
	set names to name of every application process whose visible is true
end tell
return names as text`)
	if err != nil || out == "" {
		return nil
	}
	active, _ := osa(`tell application "System Events" to get name of first application process whose frontmost is true`)
	var wins []WindowInfo
	for i, name := range strings.Split(out, "\n") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		wins = append(wins, WindowInfo{Handle: strconv.Itoa(i + 1), Title: name, Active: name == active})
	}
	return wins
}

func ControlWindow(handle, action string) ActionResult {
	wins := ListWindows()
	idx, _ := strconv.Atoi(handle)
	if idx < 1 || idx > len(wins) {
		return ActionResult{OK: false, Action: "window:" + action, Message: "Window not found."}
	}
	name := wins[idx-1].Title
	var script string
	switch strings.ToLower(action) {
	case "focus", "activate", "bring_to_front":
		script = fmt.Sprintf("tell application %s to activate", osaQuote(name))
	case "close":
		script = fmt.Sprintf("tell application %s to quit", osaQuote(name))
	case "minimize":
		script = fmt.Sprintf("tell application \"System Events\" to tell process %s to set value of attribute \"AXMinimized\" of window 1 to true", osaQuote(name))
	case "maximize":
		script = fmt.Sprintf("tell application \"System Events\" to tell process %s to set value of attribute \"AXFullScreen\" of window 1 to true", osaQuote(name))
	default:
		return ActionResult{OK: false, Action: "window:" + action, Message: "Unknown window action: " + action}
	}
	if _, err := osa(script); err != nil {
		return ActionResult{OK: false, Action: "window:" + action, Message: "macOS blocked it — grant Accessibility permission. " + err.Error()}
	}
	return ActionResult{OK: true, Action: "window:" + action, Message: fmt.Sprintf("%s: %s", action, name)}
}

func ClickAtTestPad(x, y int) ActionResult {
	if ok, why := ClickGuardTestPad(x, y, "left"); !ok {
		return ActionResult{OK: false, Action: "click", Message: why}
	}
	return ClickAt(x, y, "left", false)
}

func ClickAt(x, y int, button string, doubleClick bool) ActionResult {
	if ok, why := ClickGuard(x, y, button); !ok {
		return ActionResult{OK: false, Action: "click", Message: why}
	}
	verb := "click"
	if doubleClick {
		verb = "double click"
	}
	script := fmt.Sprintf("tell application \"System Events\" to %s at {%d, %d}", verb, x, y)
	if strings.EqualFold(button, "right") {
		if err := cgMouse(x, y, "right"); err != nil {
			return ActionResult{OK: false, Action: "click", Message: "Right-click blocked — grant Accessibility permission in System Settings > Privacy & Security."}
		}
		return ActionResult{OK: true, Action: "click", Message: fmt.Sprintf("Right-clicked (%d, %d).", x, y)}
	}
	if _, err := osa(script); err != nil {
		return ActionResult{OK: false, Action: "click", Message: "Click blocked — grant Accessibility permission in System Settings > Privacy & Security."}
	}
	return ActionResult{OK: true, Action: "click", Message: fmt.Sprintf("Clicked (%d, %d).", x, y)}
}

func MoveCursor(x, y int) ActionResult {
	if err := cgMouse(x, y, "move"); err != nil {
		return ActionResult{OK: false, Action: "move", Message: "Cursor move blocked — grant Accessibility permission."}
	}
	return ActionResult{OK: true, Action: "move", Message: fmt.Sprintf("Moved cursor (%d, %d).", x, y)}
}

// cgMouse posts a real CGEvent via JXA (built into macOS, no install):
// move / right-click down+up at absolute points.
func cgMouse(x, y int, kind string) error {
	var js string
	if kind == "move" {
		js = fmt.Sprintf("ObjC.import('CoreGraphics');var e=$.CGEventCreateMouseEvent(null,$.kCGEventMouseMoved,{x:%d,y:%d},$.kCGMouseButtonLeft);$.CGEventPost($.kCGHIDEventTap,e);", x, y)
	} else {
		js = fmt.Sprintf("ObjC.import('CoreGraphics');var d=$.CGEventCreateMouseEvent(null,$.kCGEventRightMouseDown,{x:%d,y:%d},$.kCGMouseButtonRight);$.CGEventPost($.kCGHIDEventTap,d);var u=$.CGEventCreateMouseEvent(null,$.kCGEventRightMouseUp,{x:%d,y:%d},$.kCGMouseButtonRight);$.CGEventPost($.kCGHIDEventTap,u);", x, y, x, y)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "osascript", "-l", "JavaScript", "-e", js).Run()
}

func Scroll(delta int) ActionResult {
	key := "125" // down arrow
	n := delta
	if delta < 0 {
		key = "126" // up arrow
		n = -delta
	}
	if n > 40 {
		n = 40
	}
	if n == 0 {
		n = 3
	}
	// Real scroll wheel first (works in browsers/CapCut timelines).
	wheel := -n * 3
	if delta < 0 {
		wheel = n * 3
	}
	js := fmt.Sprintf("ObjC.import('CoreGraphics');var e=$.CGEventCreateScrollWheelEvent(null,$.kCGScrollEventUnitLine,1,%d);$.CGEventPost($.kCGHIDEventTap,e);", wheel)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "osascript", "-l", "JavaScript", "-e", js).Run(); err == nil {
		return ActionResult{OK: true, Action: "scroll", Message: "Scrolled."}
	}
	script := fmt.Sprintf("tell application \"System Events\" to repeat %d times\nkey code %s\nend repeat", n, key)
	if _, err := osa(script); err != nil {
		return ActionResult{OK: false, Action: "scroll", Message: "Scroll blocked — grant Accessibility permission."}
	}
	return ActionResult{OK: true, Action: "scroll", Message: "Scrolled."}
}

func TypeText(text string) ActionResult {
	if r := []rune(text); len(r) > 2000 {
		text = string(r[:2000])
	}
	if text == "" {
		return ActionResult{OK: false, Action: "type", Message: "Empty text", MessageBN: "কোনো টেক্সট নেই"}
	}
	// Verified clipboard paste (Bangla/conjuncts): focus checked,
	// password fields refused, previous clipboard always restored
	// — including when paste is blocked (old code leaked the new
	// clipboard on the Accessibility-error path).
	focus := macPasteFocus()
	return PasteTypeText(PasteDeps{
		Focus:   macPasteFocus,
		GetClip: GetClipboard,
		SetClip: SetClipboard,
		SendPaste: func() error {
			_, err := osa(`tell application "System Events" to keystroke "v" using command down`)
			return err
		},
		TargetLabel: ClassifyPasteTarget(focus.App),
	}, text)
}

var macKeyCodes = map[string]string{
	"enter": "36", "return": "36", "tab": "48", "space": "49", "esc": "53", "escape": "53",
	"backspace": "51", "delete": "117", "up": "126", "down": "125", "left": "123", "right": "124",
	"home": "115", "end": "119", "pageup": "116", "pagedown": "121",
	"f1": "122", "f2": "120", "f3": "99", "f4": "118", "f5": "96", "f6": "97", "f7": "98",
	"f8": "100", "f9": "101", "f10": "109", "f11": "103", "f12": "111",
}

func PressHotkey(combo string) ActionResult {
	_, canon, err := security.ParseHotkey(combo)
	if err != nil {
		return ActionResult{OK: false, Action: "hotkey", Message: "Invalid hotkey blocked: " + combo}
	}
	parts := strings.Split(strings.ToLower(canon), "+")
	var mods []string
	key := ""
	for _, p := range parts {
		switch p {
		case "ctrl", "control":
			mods = append(mods, "control down")
		case "alt", "option":
			mods = append(mods, "option down")
		case "shift":
			mods = append(mods, "shift down")
		case "win", "cmd", "command", "meta", "super":
			mods = append(mods, "command down")
		default:
			key = p
		}
	}
	using := ""
	if len(mods) > 0 {
		using = " using {" + strings.Join(mods, ", ") + "}"
	}
	var script string
	if code, ok := macKeyCodes[key]; ok {
		script = fmt.Sprintf("tell application \"System Events\" to key code %s%s", code, using)
	} else if len([]rune(key)) == 1 {
		script = fmt.Sprintf("tell application \"System Events\" to keystroke %s%s", osaQuote(key), using)
	} else {
		return ActionResult{OK: false, Action: "hotkey", Message: "Unsupported Mac key: " + key}
	}
	if _, err := osa(script); err != nil {
		return ActionResult{OK: false, Action: "hotkey", Message: "Hotkey blocked — grant Accessibility permission."}
	}
	return ActionResult{OK: true, Action: "hotkey", Message: "Pressed " + strings.ToUpper(canon) + "."}
}

func MediaKey(action string) ActionResult {
	var script string
	switch strings.ToLower(action) {
	case "volume_up", "vol_up":
		script = "set volume output volume (output volume of (get volume settings) + 10)"
	case "volume_down", "vol_down":
		script = "set volume output volume (output volume of (get volume settings) - 10)"
	case "mute", "volume_mute":
		script = "set volume with output muted"
	case "unmute":
		script = "set volume without output muted"
	case "play_pause", "play", "pause":
		script = `tell application "Music" to playpause`
	case "next":
		script = `tell application "Music" to next track`
	case "previous", "prev":
		script = `tell application "Music" to previous track`
	case "brightness_up":
		script = `tell application "System Events" to key code 144`
	case "brightness_down":
		script = `tell application "System Events" to key code 145`
	default:
		return ActionResult{OK: false, Action: "media", Message: "Unknown media action: " + action}
	}
	if _, err := osa(script); err != nil {
		return ActionResult{OK: false, Action: "media", Message: "Media action failed: " + err.Error()}
	}
	return ActionResult{OK: true, Action: "media", Message: "Done: " + action}
}

func LockScreen() ActionResult {
	if _, err := osa(`tell application "System Events" to keystroke "q" using {command down, control down}`); err != nil {
		return ActionResult{OK: false, Action: "lock", Message: "Lock blocked — grant Accessibility permission."}
	}
	return ActionResult{OK: true, Action: "lock", Message: "Screen locked."}
}

func SaveScreenshot() (string, error) { return SaveScreenshotSafe() }

// Windows target names the brain emits -> real Mac apps/settings.
var macAppMap = map[string]string{
	"notepad": "TextEdit", "wordpad": "TextEdit", "calculator": "Calculator", "calc": "Calculator",
	"explorer": "Finder", "file explorer": "Finder", "files": "Finder",
	"settings": "System Settings", "control panel": "System Settings",
	"task manager": "Activity Monitor", "paint": "Preview", "photos": "Photos",
	"camera": "Photo Booth", "clock": "Clock", "calendar": "Calendar", "mail": "Mail",
	"terminal": "Terminal", "cmd": "Terminal", "powershell": "Terminal",
	"chrome": "Google Chrome", "edge": "Microsoft Edge", "firefox": "Firefox", "brave": "Brave Browser",
	"word": "Microsoft Word", "excel": "Microsoft Excel", "powerpoint": "Microsoft PowerPoint",
	"vs code": "Visual Studio Code", "store": "App Store", "microsoft store": "App Store",
	"snipping tool": "Screenshot", "voice recorder": "Voice Memos", "sticky notes": "Stickies",
	"media player": "Music", "maps": "Maps", "notes": "Notes", "browser": "Safari",
	"recycle bin": "Finder", "capcut": "CapCut", "spotify": "Spotify", "whatsapp": "WhatsApp",
	"telegram": "Telegram", "discord": "Discord", "zoom": "zoom.us", "vlc": "VLC",
	"photoshop": "Adobe Photoshop", "obs": "OBS", "steam": "Steam", "figma": "Figma",
	"notion": "Notion", "slack": "Slack",
}

var macSettingsMap = map[string]string{
	"display": "com.apple.preference.displays", "network-wifi": "com.apple.wifi-settings-extension",
	"bluetooth": "com.apple.BluetoothSettings", "sound": "com.apple.preference.sound",
	"privacy": "com.apple.preference.security", "apps": "com.apple.preferences.softwareupdate",
	"defaultapps": "com.apple.preference.general", "personalization": "com.apple.preference.desktopscreeneffect",
	"about": "com.apple.SystemProfiler.AboutExtension", "power": "com.apple.preference.battery",
	"battery": "com.apple.preference.battery", "windowsupdate": "com.apple.preferences.softwareupdate",
	"": "com.apple.preference.general",
}

func OpenTarget(target string) ActionResult {
	t := strings.TrimSpace(target)
	low := strings.ToLower(t)
	if strings.HasPrefix(low, "ms-settings:") {
		page := strings.TrimPrefix(low, "ms-settings:")
		pane, ok := macSettingsMap[page]
		if !ok {
			pane = macSettingsMap[""]
		}
		_ = exec.Command("open", "x-apple.systempreferences:"+pane).Start()
		return ActionResult{OK: true, Action: "open", Message: "Opened Mac Settings."}
	}
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
		_ = exec.Command("open", t).Start()
		return ActionResult{OK: true, Action: "open", Message: "Opened " + t}
	}
	if app, ok := macAppMap[low]; ok {
		if err := exec.Command("open", "-a", app).Run(); err != nil {
			return ActionResult{OK: false, Action: "open", Message: app + " is not installed on this Mac."}
		}
		return ActionResult{OK: true, Action: "open", Message: "Opened " + app + "."}
	}
	// Path or unknown app name: let LaunchServices try.
	if err := exec.Command("open", t).Run(); err == nil {
		return ActionResult{OK: true, Action: "open", Message: "Opened " + t}
	}
	if err := exec.Command("open", "-a", t).Run(); err == nil {
		return ActionResult{OK: true, Action: "open", Message: "Opened " + t}
	}
	return ActionResult{OK: false, Action: "open", Message: "Could not open " + t + " on this Mac."}
}

func RunShell(command string) ActionResult {
	c := strings.TrimSpace(command)
	if c == "" {
		return ActionResult{OK: false, Action: "shell", Message: "Empty command"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/zsh", "-c", c)
	out, err := runBounded(cmd, 64<<10)
	if ctx.Err() == context.DeadlineExceeded {
		return ActionResult{OK: false, Action: "shell", Message: "Command timed out after 30s.", Output: truncateOut(string(out))}
	}
	if err != nil {
		return ActionResult{OK: false, Action: "shell", Message: fmt.Sprintf("Command failed: %v", err), Output: truncateOut(string(out))}
	}
	return ActionResult{OK: true, Action: "shell", Message: "Command executed.", Output: truncateOut(string(out))}
}

func SetClipboard(text string) error {
	cmd := exec.Command("pbcopy")
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}

func GetClipboard() string {
	out, err := exec.Command("pbpaste").Output()
	if err != nil {
		return ""
	}
	return string(out)
}
