//go:build !windows && !darwin

package system

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"orbital-agent/internal/security"
)

func Init() {}

func LaunchAppWindow(url, profileDir string) (string, uint32, error) {
	if profileDir != "" {
		_ = os.MkdirAll(profileDir, 0o700)
	}
	if _, err := exec.LookPath("xdg-open"); err == nil && os.Getenv("DISPLAY") != "" {
		_ = exec.Command("xdg-open", url).Start()
	} else if runtime.GOOS == "darwin" {
		_ = exec.Command("open", url).Start()
	}
	return "default", 0, nil
}
func ShowErrorDialog(title, msg string) {}

// captureScreenRaw tries OS screenshot tools if DISPLAY is available; otherwise renders
// a crisp live telemetry preview frame so the UI stream can be tested on Linux/headless hosts.
func captureScreenRaw(maxWidth, quality int) (*ScreenFrame, error) {
	img, srcW, srcH, simulated, err := captureImage(maxWidth)
	if err != nil {
		return nil, err
	}
	jpg, err := encodeJPEG(img, quality)
	if err != nil {
		return nil, err
	}
	return &ScreenFrame{
		JPEG: jpg, Width: img.Bounds().Dx(), Height: img.Bounds().Dy(),
		SourceWidth: srcW, SourceHeight: srcH,
		CapturedAt: time.Now(), Simulated: simulated,
	}, nil
}

// VisibleWindowRects: no window enumeration off Windows (preview only).
func VisibleWindowRects() []WindowRect { return nil }

func captureImage(maxWidth int) (*image.RGBA, int, int, bool, error) {
	if os.Getenv("DISPLAY") != "" {
		if bin, err := exec.LookPath("scrot"); err == nil {
			tmp := filepath.Join(os.TempDir(), "orbital_preview.jpg")
			if exec.Command(bin, "-o", "-q", "85", tmp).Run() == nil {
				if f, err := os.Open(tmp); err == nil {
					defer f.Close()
					if decoded, err := jpeg.Decode(f); err == nil {
						b := decoded.Bounds()
						img := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
						for y := 0; y < b.Dy(); y++ {
							for x := 0; x < b.Dx(); x++ {
								img.Set(x, y, decoded.At(b.Min.X+x, b.Min.Y+y))
							}
						}
						return img, b.Dx(), b.Dy(), false, nil
					}
				}
			}
		}
	}

	w, h := 960, 540
	if maxWidth > 0 && maxWidth < w {
		w = maxWidth
		h = (w * 9) / 16
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	t := float64(time.Now().UnixNano()) / 1e9

	cx := float64(w) * (0.5 + 0.08*math.Sin(t*0.7))
	cy := float64(h) * (0.5 + 0.06*math.Cos(t*0.5))
	maxR := float64(w) * 0.55

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dx := float64(x) - cx
			dy := float64(y) - cy
			d := math.Sqrt(dx*dx+dy*dy) / maxR
			glow := math.Exp(-d * d * 3.0)
			ring := math.Exp(-math.Pow((d-0.36-0.02*math.Sin(t*2.0))*18.0, 2))
			ring2 := math.Exp(-math.Pow((d-0.55+0.02*math.Cos(t*1.3))*22.0, 2))

			r := 14.0 + 18.0*glow + 40.0*ring + 22.0*ring2
			g := 22.0 + 82.0*glow + 165.0*ring + 90.0*ring2
			b := 30.0 + 96.0*glow + 180.0*ring + 135.0*ring2

			// Subtle scanline
			scan := 0.96 + 0.04*math.Sin(float64(y)*0.35-t*4.0)
			r *= scan
			g *= scan
			b *= scan

			img.SetRGBA(x, y, color.RGBA{
				R: clampByte(r),
				G: clampByte(g),
				B: clampByte(b),
				A: 255,
			})
		}
	}

	// Draw soft center core crosshair
	ix, iy := w/2, h/2
	for i := -18; i <= 18; i++ {
		if ix+i >= 0 && ix+i < w {
			img.SetRGBA(ix+i, iy, color.RGBA{120, 240, 230, 255})
		}
		if iy+i >= 0 && iy+i < h {
			img.SetRGBA(ix, iy+i, color.RGBA{120, 240, 230, 255})
		}
	}

	return img, 1920, 1080, true, nil
}

func clampByte(v float64) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

func GetStats() SystemStats {
	host, _ := os.Hostname()
	st := SystemStats{
		OS:             runtime.GOOS,
		Arch:           runtime.GOARCH,
		Hostname:       host,
		CPUCount:       runtime.NumCPU(),
		BatteryPercent: -1,
		ScreenWidth:    1920,
		ScreenHeight:   1080,
		CursorX:        960,
		CursorY:        540,
		ActiveWindow:   "Orbital Agent Preview (non-Windows)",
		ControlsLive:   false,
		Timestamp:      time.Now().Format(time.RFC3339),
	}
	if data, err := os.ReadFile("/proc/meminfo"); err == nil {
		var totalKB, availKB uint64
		for _, line := range strings.Split(string(data), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			v, _ := strconv.ParseUint(fields[1], 10, 64)
			if fields[0] == "MemTotal:" {
				totalKB = v
			} else if fields[0] == "MemAvailable:" {
				availKB = v
			}
		}
		if totalKB > 0 {
			st.MemoryTotalMB = totalKB / 1024
			st.MemoryUsedMB = (totalKB - availKB) / 1024
			st.MemoryPercent = float64(totalKB-availKB) * 100 / float64(totalKB)
		}
	}
	return st
}

func ListWindows() []WindowInfo {
	return []WindowInfo{
		{Handle: "1", Title: "Orbital Agent Desktop Preview", Active: true},
		{Handle: "2", Title: "Demo Browser Window", Active: false},
		{Handle: "3", Title: "Demo Terminal", Active: false},
	}
}

func ControlWindow(handle, action string) ActionResult {
	return ActionResult{
		OK:        true,
		Action:    "window:" + action,
		Message:   fmt.Sprintf("Simulated window %s (native control activates in Windows .exe).", action),
		MessageBN: fmt.Sprintf("উইন্ডো %s সিমুলেটেড (উইন্ডোজ .exe এ লাইভ কাজ করবে)।", action),
	}
}

func ClickAtTestPad(x, y int) ActionResult {
	if ok, why := ClickGuardTestPad(x, y, "left"); !ok {
		return ActionResult{OK: false, Action: "click", Message: why, MessageBN: "ক্লিক করা যায়নি: " + why}
	}
	return ClickAt(x, y, "left", false)
}

func ClickAt(x, y int, button string, doubleClick bool) ActionResult {
	return ActionResult{
		OK:        true,
		Action:    "click",
		Message:   fmt.Sprintf("Simulated %s click at (%d, %d) — live on Windows .exe.", button, x, y),
		MessageBN: fmt.Sprintf("(%d, %d) এ সিমুলেটেড ক্লিক — উইন্ডোজ .exe এ লাইভ কাজ করবে।", x, y),
	}
}

func MoveCursor(x, y int) ActionResult {
	return ActionResult{
		OK:        true,
		Action:    "move",
		Message:   fmt.Sprintf("Simulated move to (%d, %d).", x, y),
		MessageBN: fmt.Sprintf("(%d, %d) এ সিমুলেটেড মুভ।", x, y),
	}
}

func Scroll(delta int) ActionResult {
	return ActionResult{
		OK:        true,
		Action:    "scroll",
		Message:   fmt.Sprintf("Simulated scroll %d.", delta),
		MessageBN: fmt.Sprintf("সিমুলেটেড স্ক্রল %d।", delta),
	}
}

func TypeText(text string) ActionResult {
	if r := []rune(text); len(r) > 2000 {
		text = string(r[:2000])
	}
	return ActionResult{
		OK:        true,
		Action:    "type",
		Message:   fmt.Sprintf("Simulated typing %d chars (live Unicode typing on Windows .exe).", len([]rune(text))),
		MessageBN: fmt.Sprintf("%d অক্ষর সিমুলেটেড টাইপিং (উইন্ডোজ .exe এ বাংলা+ইংরেজি লাইভ টাইপ হবে)।", len([]rune(text))),
	}
}

func PressHotkey(combo string) ActionResult {
	if _, canon, err := security.ParseHotkey(combo); err != nil {
		return ActionResult{OK: false, Action: "hotkey", Message: "Invalid hotkey blocked: " + combo, MessageBN: "ভুল হটকি আটকানো হয়েছে: " + combo}
	} else {
		combo = canon
	}
	return ActionResult{
		OK:        true,
		Action:    "hotkey",
		Message:   fmt.Sprintf("Simulated hotkey %s.", strings.ToUpper(combo)),
		MessageBN: fmt.Sprintf("সিমুলেটেড হটকি %s।", strings.ToUpper(combo)),
	}
}

func MediaKey(action string) ActionResult {
	return ActionResult{
		OK:        true,
		Action:    "media",
		Message:   fmt.Sprintf("Simulated media action: %s.", action),
		MessageBN: fmt.Sprintf("সিমুলেটেড মিডিয়া অ্যাকশন: %s।", action),
	}
}

func LockScreen() ActionResult {
	return ActionResult{
		OK:        true,
		Action:    "lock",
		Message:   "Simulated screen lock (active on Windows .exe).",
		MessageBN: "সিমুলেটেড স্ক্রিন লক (উইন্ডোজ .exe এ সক্রিয়)।",
	}
}

func SaveScreenshot() (string, error) {
	return SaveScreenshotSafe()
}

func OpenTarget(target string) ActionResult {
	return ActionResult{
		OK:        true,
		Action:    "open",
		Message:   fmt.Sprintf("Simulated opening %s (launches natively on Windows .exe).", target),
		MessageBN: fmt.Sprintf("%s খোলার সিমুলেশন (উইন্ডোজ .exe এ সরাসরি খুলবে)।", target),
	}
}

func RunShell(command string) ActionResult {
	c := strings.TrimSpace(command)
	if c == "" {
		return ActionResult{OK: false, Action: "shell", Message: "Empty command", MessageBN: "খালি কমান্ড"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", c)
	out, err := runBounded(cmd, 64<<10)
	if ctx.Err() == context.DeadlineExceeded {
		return ActionResult{OK: false, Action: "shell", Message: "Command timed out after 30s.", MessageBN: "কমান্ড ৩০ সেকেন্ডে শেষ হয়নি।", Output: truncateOut(string(out))}
	}
	text := truncateOut(string(out))
	if err != nil {
		return ActionResult{OK: false, Action: "shell", Message: fmt.Sprintf("Command failed: %v", err), MessageBN: "কমান্ড ব্যর্থ হয়েছে", Output: text}
	}
	return ActionResult{OK: true, Action: "shell", Message: "Command executed.", MessageBN: "কমান্ড সম্পন্ন হয়েছে।", Output: text}
}

func SetClipboard(text string) error {
	if bin, err := exec.LookPath("xclip"); err == nil && os.Getenv("DISPLAY") != "" {
		cmd := exec.Command(bin, "-selection", "clipboard")
		cmd.Stdin = strings.NewReader(text)
		return cmd.Run()
	}
	return nil
}

func GetClipboard() string {
	if bin, err := exec.LookPath("xclip"); err == nil && os.Getenv("DISPLAY") != "" {
		out, err := exec.Command(bin, "-selection", "clipboard", "-o").Output()
		if err == nil {
			return string(out)
		}
	}
	return ""
}
