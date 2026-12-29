//go:build windows

package system

import (
	"context"
	"fmt"
	"image"
	"math"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"orbital-agent/internal/security"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")

	procSetProcessDPIAware            = user32.NewProc("SetProcessDPIAware")
	procSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	procGetSystemMetrics              = user32.NewProc("GetSystemMetrics")
	procGetDC                         = user32.NewProc("GetDC")
	procReleaseDC                     = user32.NewProc("ReleaseDC")
	procGetCursorPos                  = user32.NewProc("GetCursorPos")
	procSetCursorPos                  = user32.NewProc("SetCursorPos")
	procMouseEvent                    = user32.NewProc("mouse_event")
	procKeybdEvent                    = user32.NewProc("keybd_event")
	procSendInput                     = user32.NewProc("SendInput")
	procEnumWindows                   = user32.NewProc("EnumWindows")
	procGetWindowRect                 = user32.NewProc("GetWindowRect")
	procIsIconic                      = user32.NewProc("IsIconic")
	procIsWindowVisible               = user32.NewProc("IsWindowVisible")
	procGetWindowTextLengthW          = user32.NewProc("GetWindowTextLengthW")
	procGetWindowTextW                = user32.NewProc("GetWindowTextW")
	procGetForegroundWindow           = user32.NewProc("GetForegroundWindow")
	procWindowFromPoint               = user32.NewProc("WindowFromPoint")
	procGetAncestor                   = user32.NewProc("GetAncestor")
	procSetForegroundWindow           = user32.NewProc("SetForegroundWindow")
	procShowWindow                    = user32.NewProc("ShowWindow")
	procPostMessageW                  = user32.NewProc("PostMessageW")
	procLockWorkStation               = user32.NewProc("LockWorkStation")
	procMessageBoxW                   = user32.NewProc("MessageBoxW")
	procOpenClipboard                 = user32.NewProc("OpenClipboard")
	procCloseClipboard                = user32.NewProc("CloseClipboard")
	procEmptyClipboard                = user32.NewProc("EmptyClipboard")
	procGetClipboardData              = user32.NewProc("GetClipboardData")
	procSetClipboardData              = user32.NewProc("SetClipboardData")

	procCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	procSelectObject           = gdi32.NewProc("SelectObject")
	procBitBlt                 = gdi32.NewProc("BitBlt")
	procDeleteObject           = gdi32.NewProc("DeleteObject")
	procDeleteDC               = gdi32.NewProc("DeleteDC")
	procGetDIBits              = gdi32.NewProc("GetDIBits")

	procGlobalMemoryStatusEx = kernel32.NewProc("GlobalMemoryStatusEx")
	procGetSystemPowerStatus = kernel32.NewProc("GetSystemPowerStatus")
	procGlobalAlloc          = kernel32.NewProc("GlobalAlloc")
	procGlobalLock           = kernel32.NewProc("GlobalLock")
	procGlobalUnlock         = kernel32.NewProc("GlobalUnlock")
	procGlobalFree           = kernel32.NewProc("GlobalFree")
	procRtlMoveMemory        = kernel32.NewProc("RtlMoveMemory")
	procLstrlenW             = kernel32.NewProc("lstrlenW")

	procShellExecuteW    = shell32.NewProc("ShellExecuteW")
	procOpenInputDesktop = user32.NewProc("OpenInputDesktop")
	procCloseDesktop     = user32.NewProc("CloseDesktop")
)

const (
	smCXScreen = 0
	smCYScreen = 1
	srcCopy    = 0x00CC0020
	captureBlt = 0x40000000
	biRGB      = 0
	dibRGB     = 0

	mouseEventLeftDown    = 0x0002
	mouseEventLeftUp      = 0x0004
	mouseEventRightDown   = 0x0008
	mouseEventRightUp     = 0x0010
	mouseEventMiddleDown  = 0x0020
	mouseEventMiddleUp    = 0x0040
	mouseEventWheel       = 0x0800
	mouseEventMove        = 0x0001
	mouseEventAbsolute    = 0x8000
	mouseEventVirtualDesk = 0x4000
	smXVirtual            = 76
	smYVirtual            = 77
	smCXVirtual           = 78
	smCYVirtual           = 79
	inputMouse            = 0

	inputKeyboard    = 1
	keyEventKeyUp    = 0x0002
	keyEventUnicode  = 0x0004
	wmClose          = 0x0010
	swMinimize       = 6
	swMaximize       = 3
	swRestore        = 9
	cfUnicodeText    = 13
	gmemMoveable     = 0x0002
	vkVolumeMute     = 0xAD
	vkVolumeDown     = 0xAE
	vkVolumeUp       = 0xAF
	vkMediaPlayPause = 0xB3
	vkMediaNext      = 0xB0
	vkMediaPrev      = 0xB1
)

type point struct {
	X int32
	Y int32
}

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

type bitmapInfo struct {
	Header bitmapInfoHeader
	Colors [1]uint32
}

type keybdInput struct {
	Vk        uint16
	Scan      uint16
	Flags     uint32
	Time      uint32
	ExtraInfo uintptr
}

// 64-bit Windows INPUT layout (40 bytes: 4 byte type + 4 byte pad + 32 byte union).
type winInput struct {
	Type uint32
	_    uint32
	Data [32]byte
}

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

type systemPowerStatus struct {
	ACLineStatus        byte
	BatteryFlag         byte
	BatteryLifePercent  byte
	SystemStatusFlag    byte
	BatteryLifeTime     uint32
	BatteryFullLifeTime uint32
}

// Init declares PerMonitorV2 DPI awareness (also in the embedded
// manifest, orbital.manifest) BEFORE any window exists, so window sizes,
// screen capture and mouse clicks are physical px at 100/125/150% alike.
// v3.5 only called legacy SetProcessDPIAware (system-DPI), so the pill
// was sized/placed wrong on scaled displays. Falls back gracefully.
func init() {
	topmostOwnAt = func(x, y int) bool {
		h := rootWindowAt(x, y)
		return h != 0 && IsOwnTitle(windowTitle(h))
	}
}

func Init() {
	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = -4 (sign-extended).
	if r, _, _ := procSetProcessDpiAwarenessContext.Call(^uintptr(3)); r == 0 {
		_, _, _ = procSetProcessDPIAware.Call()
	}
}

func screenSize() (int, int) {
	w, _, _ := procGetSystemMetrics.Call(smCXScreen)
	h, _, _ := procGetSystemMetrics.Call(smCYScreen)
	if w <= 0 || h <= 0 {
		return 1920, 1080
	}
	return int(w), int(h)
}

func cursorPos() (int, int) {
	var p point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	return int(p.X), int(p.Y)
}

func foregroundHwnd() uintptr {
	h, _, _ := procGetForegroundWindow.Call()
	return h
}

// rootWindowAt returns the top-level window under a screen point
// (WindowFromPoint + GetAncestor GA_ROOT), 0 when none. Used to
// recheck, right before input is sent, that the window the action
// was aimed at is still the window that will receive it.
func rootWindowAt(x, y int) uintptr {
	// POINT is passed by value: two int32 packed into one register.
	packed := uintptr(uint32(int32(x))) | uintptr(uint32(int32(y)))<<32
	h, _, _ := procWindowFromPoint.Call(packed)
	if h == 0 {
		return 0
	}
	const gaRoot = 2
	root, _, _ := procGetAncestor.Call(h, gaRoot)
	if root != 0 {
		return root
	}
	return h
}

func windowTitle(hwnd uintptr) string {
	length, _, _ := procGetWindowTextLengthW.Call(hwnd)
	if length == 0 {
		return ""
	}
	buf := make([]uint16, length+1)
	_, _, _ = procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), length+1)
	return syscall.UTF16ToString(buf)
}

// captureScreenRaw captures the live Windows desktop using GDI BitBlt + GetDIBits.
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

// captureImage returns the raw (downscaled) desktop image so CaptureSafe can
// mask private/own window rects BEFORE anything is encoded or sent.
func captureImage(maxWidth int) (*image.RGBA, int, int, bool, error) {
	srcW, srcH := screenSize()
	if maxWidth < 320 {
		maxWidth = 1280
	}

	hdcScreen, _, _ := procGetDC.Call(0)
	if hdcScreen == 0 {
		return nil, 0, 0, false, fmt.Errorf("GetDC failed")
	}
	defer procReleaseDC.Call(0, hdcScreen)

	hdcMem, _, _ := procCreateCompatibleDC.Call(hdcScreen)
	if hdcMem == 0 {
		return nil, 0, 0, false, fmt.Errorf("CreateCompatibleDC failed")
	}
	defer procDeleteDC.Call(hdcMem)

	hbm, _, _ := procCreateCompatibleBitmap.Call(hdcScreen, uintptr(srcW), uintptr(srcH))
	if hbm == 0 {
		return nil, 0, 0, false, fmt.Errorf("CreateCompatibleBitmap failed")
	}
	defer procDeleteObject.Call(hbm)

	oldObj, _, _ := procSelectObject.Call(hdcMem, hbm)
	defer procSelectObject.Call(hdcMem, oldObj)

	ok, _, _ := procBitBlt.Call(
		hdcMem, 0, 0, uintptr(srcW), uintptr(srcH),
		hdcScreen, 0, 0, srcCopy|captureBlt,
	)
	if ok == 0 {
		// Retry without CAPTUREBLT for environments where layered capture is blocked
		ok, _, _ = procBitBlt.Call(
			hdcMem, 0, 0, uintptr(srcW), uintptr(srcH),
			hdcScreen, 0, 0, srcCopy,
		)
		if ok == 0 {
			return nil, 0, 0, false, fmt.Errorf("BitBlt failed")
		}
	}

	var bi bitmapInfo
	bi.Header.Size = uint32(unsafe.Sizeof(bi.Header))
	bi.Header.Width = int32(srcW)
	bi.Header.Height = -int32(srcH) // top-down DIB
	bi.Header.Planes = 1
	bi.Header.BitCount = 32
	bi.Header.Compression = biRGB

	raw := getRawBuf(srcW * srcH * 4)
	defer putRawBuf(raw)
	lines, _, _ := procGetDIBits.Call(
		hdcMem, hbm, 0, uintptr(srcH),
		uintptr(unsafe.Pointer(&raw[0])),
		uintptr(unsafe.Pointer(&bi)),
		dibRGB,
	)
	if lines == 0 {
		return nil, 0, 0, false, fmt.Errorf("GetDIBits failed")
	}

	dstW, dstH := srcW, srcH
	if srcW > maxWidth {
		dstW = maxWidth
		dstH = (srcH * maxWidth) / srcW
		if dstH < 1 {
			dstH = 1
		}
	}

	img := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	colMap := columnMap(srcW, dstW)
	for y := 0; y < dstH; y++ {
		sy := (y * srcH) / dstH
		srcRow := sy * srcW * 4
		dstRow := y * img.Stride
		for x := 0; x < dstW; x++ {
			si := srcRow + colMap[x]*4
			di := dstRow + x*4
			// BGRA -> RGBA
			img.Pix[di] = raw[si+2]
			img.Pix[di+1] = raw[si+1]
			img.Pix[di+2] = raw[si]
			img.Pix[di+3] = 255
		}
	}

	return img, srcW, srcH, false, nil
}

var rawBufPool sync.Pool

func getRawBuf(n int) []byte {
	if v := rawBufPool.Get(); v != nil {
		if b := v.([]byte); cap(b) >= n {
			return b[:n]
		}
	}
	return make([]byte, n)
}
func putRawBuf(b []byte) { rawBufPool.Put(b[:0]) }

var colMapCache sync.Map // "srcW/dstW" -> []int

func columnMap(srcW, dstW int) []int {
	key := fmt.Sprintf("%d/%d", srcW, dstW)
	if v, ok := colMapCache.Load(key); ok {
		return v.([]int)
	}
	m := make([]int, dstW)
	for x := 0; x < dstW; x++ {
		m[x] = (x * srcW) / dstW
	}
	colMapCache.Store(key, m)
	return m
}

// GetStats returns real Windows CPU, RAM, battery, screen, and cursor info.
func GetStats() SystemStats {
	host, _ := os.Hostname()
	sw, sh := screenSize()
	cx, cy := cursorPos()
	fg, _, _ := procGetForegroundWindow.Call()

	st := SystemStats{
		OS:             "Windows",
		Arch:           runtime.GOARCH,
		Hostname:       host,
		CPUCount:       runtime.NumCPU(),
		BatteryPercent: -1,
		ScreenWidth:    sw,
		ScreenHeight:   sh,
		CursorX:        cx,
		CursorY:        cy,
		ActiveWindow:   windowTitle(fg),
		ControlsLive:   true,
		Timestamp:      time.Now().Format(time.RFC3339),
	}

	var mem memoryStatusEx
	mem.Length = uint32(unsafe.Sizeof(mem))
	if r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&mem))); r != 0 {
		st.MemoryTotalMB = mem.TotalPhys / (1024 * 1024)
		st.MemoryUsedMB = (mem.TotalPhys - mem.AvailPhys) / (1024 * 1024)
		st.MemoryPercent = float64(mem.MemoryLoad)
	}

	var pwr systemPowerStatus
	if r, _, _ := procGetSystemPowerStatus.Call(uintptr(unsafe.Pointer(&pwr))); r != 0 {
		if pwr.BatteryLifePercent <= 100 {
			st.BatteryPercent = int(pwr.BatteryLifePercent)
		}
		st.Charging = pwr.ACLineStatus == 1
		st.BatterySaver = pwr.SystemStatusFlag == 1
	}
	st.Locked = workstationLocked()

	return st
}

// workstationLocked: OpenInputDesktop fails on the secure/lock desktop.
func workstationLocked() bool {
	h, _, _ := procOpenInputDesktop.Call(0, 0, 0x0001) // DESKTOP_READOBJECTS
	if h == 0 {
		return true
	}
	_, _, _ = procCloseDesktop.Call(h)
	return false
}

// ListWindows returns visible titled top-level windows.
// CRITICAL: syscall.NewCallback has a small process-wide budget; creating
// one per capture/enumeration leaks slots and live feed dies after ~2 min.
// All callbacks are created ONCE at package level and reused.
var (
	enumMu        sync.Mutex
	enumFG        uintptr
	enumList      []WindowInfo
	enumRects     []WindowRect
	enumMode      int // 1=list, 2=rects
	enumWindowsCB = syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		if vis, _, _ := procIsWindowVisible.Call(hwnd); vis == 0 {
			return 1
		}
		if enumMode == 2 {
			if iconic, _, _ := procIsIconic.Call(hwnd); iconic != 0 {
				return 1
			}
			if r, ok := windowRect(hwnd); ok {
				enumRects = append(enumRects, WindowRect{Title: windowTitle(hwnd), Rect: r})
			}
			return 1
		}
		title := strings.TrimSpace(windowTitle(hwnd))
		if title == "" {
			return 1
		}
		wi := WindowInfo{Handle: fmt.Sprintf("%d", hwnd), Title: title, Active: hwnd == enumFG}
		if r, ok := windowRect(hwnd); ok {
			wi.X, wi.Y = r.Min.X, r.Min.Y
			wi.Width, wi.Height = r.Dx(), r.Dy()
		}
		enumList = append(enumList, wi)
		return 1
	})
)

func ListWindows() []WindowInfo {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumFG, _, _ = procGetForegroundWindow.Call()
	enumList = nil
	enumMode = 1
	_, _, _ = procEnumWindows.Call(enumWindowsCB, 0)
	return enumList
}

type winRect struct{ Left, Top, Right, Bottom int32 }

func windowRect(hwnd uintptr) (image.Rectangle, bool) {
	var r winRect
	ok, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	if ok == 0 || r.Right <= r.Left || r.Bottom <= r.Top {
		return image.Rectangle{}, false
	}
	return image.Rect(int(r.Left), int(r.Top), int(r.Right), int(r.Bottom)), true
}

// VisibleWindowRects enumerates every visible, non-minimised top-level
// window with its title and screen rect — including BACKGROUND windows, so
// CaptureSafe can mask private ones (bank/WhatsApp/password) even when they
// are not in the foreground (v3.1 audit fix #6).
func VisibleWindowRects() []WindowRect {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumRects = nil
	enumMode = 2
	_, _, _ = procEnumWindows.Call(enumWindowsCB, 0)
	return enumRects
}

func ControlWindow(handle, action string) ActionResult {
	h, err := strconv.ParseUint(handle, 10, 64)
	if err != nil {
		return ActionResult{OK: false, Action: "window", Message: "Invalid window handle", MessageBN: "অবৈধ উইন্ডো হ্যান্ডেল"}
	}
	hwnd := uintptr(h)
	ok := uintptr(1)
	switch strings.ToLower(action) {
	case "focus":
		_, _, _ = procShowWindow.Call(hwnd, swRestore)
		ok, _, _ = procSetForegroundWindow.Call(hwnd)
		if ok == 0 && foregroundHwnd() != hwnd {
			return ActionResult{OK: false, Action: "window", Message: "Windows refused to focus that window.", MessageBN: "উইন্ডোজ ওই উইন্ডো সামনে আনতে দেয়নি।"}
		}
	case "minimize":
		ok, _, _ = procShowWindow.Call(hwnd, swMinimize)
	case "maximize":
		ok, _, _ = procShowWindow.Call(hwnd, swMaximize)
	case "close":
		ok, _, _ = procPostMessageW.Call(hwnd, wmClose, 0, 0)
		if ok == 0 {
			return ActionResult{OK: false, Action: "window", Message: "Close message was refused.", MessageBN: "বন্ধ করার বার্তা পৌঁছায়নি।"}
		}
	default:
		return ActionResult{OK: false, Action: "window", Message: "Unknown window action", MessageBN: "অজানা উইন্ডো অ্যাকশন"}
	}
	outcome := OutcomeUnknown
	if strings.ToLower(action) == "focus" && foregroundHwnd() == hwnd {
		outcome = OutcomeSucceeded
	}
	return ActionResult{
		OK:        true,
		Action:    "window:" + action,
		Outcome:   outcome,
		Message:   fmt.Sprintf("Window %s completed.", action),
		MessageBN: fmt.Sprintf("উইন্ডো %s সম্পন্ন হয়েছে।", action),
	}
}

type mouseInput struct {
	Dx        int32
	Dy        int32
	MouseData uint32
	Flags     uint32
	Time      uint32
	ExtraInfo uintptr
}

func makeMouseInput(mi mouseInput) winInput {
	var in winInput
	in.Type = inputMouse
	*(*mouseInput)(unsafe.Pointer(&in.Data[0])) = mi
	return in
}

func virtualDesktop() (ox, oy, w, h int) {
	g := func(i uintptr) int { v, _, _ := procGetSystemMetrics.Call(i); return int(int32(v)) }
	ox, oy, w, h = g(smXVirtual), g(smYVirtual), g(smCXVirtual), g(smCYVirtual)
	if w <= 0 || h <= 0 {
		w, h = screenSize()
		ox, oy = 0, 0
	}
	return
}

// sendMouseAbsolute sends one absolute mouse event via SendInput and
// reports how many events Windows accepted (0 = blocked, e.g. UIPI
// elevated foreground window — must surface, never fake success).
func sendMouseAbsolute(x, y int, flags uintptr) int {
	ox, oy, w, h := virtualDesktop()
	nx, ny := NormalizeAbsolute(x, y, ox, oy, w, h)
	in := makeMouseInput(mouseInput{Dx: nx, Dy: ny,
		Flags: uint32(flags) | mouseEventAbsolute | mouseEventVirtualDesk})
	sent, _, _ := procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	return int(sent)
}

// glideCursorTo flies the cursor to (x,y) with eased motion
// (v7.26 companion animation). Returns false if the user took over
// the mouse mid-flight (cursor far from the expected path) — the
// caller must pause instead of fighting the user.
func glideCursorTo(x, y int) bool {
	x0, y0 := cursorPos()
	dist := math.Hypot(float64(x-x0), float64(y-y0))
	CompanionEvent(x0, y0, "pointer")
	if dist < 8 {
		if sendMouseAbsolute(x, y, mouseEventMove) != 1 {
			_, _, _ = procSetCursorPos.Call(uintptr(int64(x)), uintptr(int64(y)))
		}
		MarkAgentCursor(x, y)
		return true
	}
	dur := time.Duration(GlideDurationMs(dist)) * time.Millisecond
	steps := int(dur / (16 * time.Millisecond)) // ~60fps
	if steps < 6 {
		steps = 6
	}
	for i := 1; i <= steps; i++ {
		px, py := GlidePoint(x0, y0, x, y, float64(i)/float64(steps))
		if sendMouseAbsolute(px, py, mouseEventMove) != 1 {
			_, _, _ = procSetCursorPos.Call(uintptr(int64(px)), uintptr(int64(py)))
		}
		MarkAgentCursor(px, py)
		CompanionEvent(px, py, "pointer")
		if i < steps {
			time.Sleep(dur / time.Duration(steps))
			cx, cy := cursorPos()
			if dx, dy := cx-px, cy-py; dx*dx+dy*dy > 60*60 {
				return false // user grabbed the mouse: pause
			}
		}
	}
	return true
}

// ClickAt clicks at absolute screen coordinates (x, y).
func ClickAt(x, y int, button string, doubleClick bool) ActionResult {
	return clickAt(x, y, button, doubleClick, false)
}

// ClickAtTestPad clicks the Settings self-test pad inside Orbital's own
// panel (explicit user-initiated test only; see ClickGuardTestPad).
func ClickAtTestPad(x, y int) ActionResult {
	return clickAt(x, y, "left", false, true)
}

func clickAt(x, y int, button string, doubleClick, allowOwn bool) ActionResult {
	if BackgroundMode() {
		bx, by := cursorPos()
		defer func() {
			_, _, _ = procSetCursorPos.Call(uintptr(int64(bx)), uintptr(int64(by)))
			MarkAgentCursor(bx, by)
		}()
	}
	guard := ClickGuard
	if allowOwn {
		guard = ClickGuardTestPad
	}
	if ok, why := guard(x, y, button); !ok {
		return ActionResult{OK: false, Action: "click", Message: why, MessageBN: "ক্লিক করা যায়নি: " + why}
	}
	// Foreground/window-under-point captured at entry, rechecked
	// after the move+dwell right before the click is sent: a popup
	// or focus change in between must not receive the click.
	fgAtEntry := foregroundHwnd()
	underAtEntry := rootWindowAt(x, y)
	var down, up uintptr
	switch strings.ToLower(button) {
	case "right":
		down, up = mouseEventRightDown, mouseEventRightUp
	case "middle":
		down, up = mouseEventMiddleDown, mouseEventMiddleUp
	default:
		down, up = mouseEventLeftDown, mouseEventLeftUp
		button = "left"
	}
	// Glide first (eased companion flight), then verify arrival.
	if !glideCursorTo(x, y) {
		return ActionResult{OK: false, Action: "click",
			Message:   "You moved the mouse, so I paused instead of clicking.",
			MessageBN: "আপনি মাউস সরিয়েছেন, তাই ক্লিক না করে থামলাম।"}
	}
	time.Sleep(30 * time.Millisecond)
	cx, cy := cursorPos()
	if dx, dy := cx-x, cy-y; dx*dx+dy*dy > 6*6 {
		_, _, _ = procSetCursorPos.Call(uintptr(int64(x)), uintptr(int64(y)))
		time.Sleep(30 * time.Millisecond)
		cx, cy = cursorPos()
		if dx, dy := cx-x, cy-y; dx*dx+dy*dy > 6*6 {
			return ActionResult{OK: false, Action: "click",
				Message:   fmt.Sprintf("Mouse could not reach (%d, %d); it is at (%d, %d). An elevated/admin window may be blocking input.", x, y, cx, cy),
				MessageBN: fmt.Sprintf("মাউস (%d, %d) অবস্থানে যেতে পারেনি, আছে (%d, %d)-এ। অ্যাডমিন উইন্ডো আটকে দিতে পারে।", x, y, cx, cy)}
		}
	}
	if foregroundHwnd() != fgAtEntry || rootWindowAt(x, y) != underAtEntry {
		return ActionResult{OK: false, Action: "click",
			Message:   "The screen changed before the click, so I did not click.",
			MessageBN: "ক্লিকের আগে স্ক্রিন বদলে গেছে, তাই ক্লিক করিনি।"}
	}
	MarkAgentCursor(x, y)
	clicks := 1
	if doubleClick {
		clicks = 2
	}
	for i := 0; i < clicks; i++ {
		if sendMouseAbsolute(x, y, down) != 1 || sendMouseAbsolute(x, y, up) != 1 {
			return ActionResult{OK: false, Action: "click",
				Message:   "Click was blocked by Windows (SendInput refused). The target window may be running as administrator.",
				MessageBN: "উইন্ডোজ ক্লিক আটকে দিয়েছে। টার্গেট উইন্ডো অ্যাডমিন হিসেবে চলতে পারে।"}
		}
		time.Sleep(20 * time.Millisecond)
		if doubleClick && i == 0 {
			time.Sleep(60 * time.Millisecond)
		}
	}
	CompanionEvent(x, y, "pulse")
	time.Sleep(180 * time.Millisecond)
	return ActionResult{
		OK:        true,
		Action:    "click",
		Message:   fmt.Sprintf("Done: clicked %s at (%d, %d).", button, x, y),
		MessageBN: fmt.Sprintf("হয়ে গেছে: (%d, %d) অবস্থানে %s ক্লিক করা হয়েছে।", x, y, button),
	}
}

func MoveCursor(x, y int) ActionResult {
	if BackgroundMode() {
		return ActionResult{OK: true, Action: "move", Message: "Background mode: your pointer stayed where it was.", MessageBN: "ব্যাকগ্রাউন্ড মোড: আপনার পয়েন্টার যেখানে ছিল সেখানেই আছে।"}
	}
	if !glideCursorTo(x, y) {
		return ActionResult{OK: false, Action: "move",
			Message:   "You moved the mouse, so I paused.",
			MessageBN: "আপনি মাউস সরিয়েছেন, তাই থামলাম।"}
	}
	time.Sleep(20 * time.Millisecond)
	if cx, cy := cursorPos(); (cx-x)*(cx-x)+(cy-y)*(cy-y) > 36 {
		return ActionResult{OK: false, Action: "move", Message: fmt.Sprintf("Cursor did not reach (%d, %d); it is at (%d, %d).", x, y, cx, cy), MessageBN: "কার্সার লক্ষ্যে পৌঁছায়নি।"}
	}
	MarkAgentCursor(x, y)
	return ActionResult{
		OK:        true,
		Action:    "move",
		Message:   fmt.Sprintf("Moved cursor to (%d, %d).", x, y),
		MessageBN: fmt.Sprintf("কার্সার (%d, %d) অবস্থানে সরানো হয়েছে।", x, y),
	}
}

func Scroll(delta int) ActionResult {
	if BackgroundMode() {
		bx, by := cursorPos()
		defer func() {
			_, _, _ = procSetCursorPos.Call(uintptr(int64(bx)), uintptr(int64(by)))
			MarkAgentCursor(bx, by)
		}()
	}
	// Guard: the window under the cursor (the wheel target) and
	// the foreground must be the same at send time as at entry.
	cx, cy := cursorPos()
	fgAtEntry := foregroundHwnd()
	underAtEntry := rootWindowAt(cx, cy)
	if foregroundHwnd() != fgAtEntry || rootWindowAt(cx, cy) != underAtEntry {
		return ActionResult{OK: false, Action: "scroll",
			Message:   "The screen changed before scrolling, so I did not scroll.",
			MessageBN: "স্ক্রলের আগে স্ক্রিন বদলে গেছে, তাই স্ক্রল করিনি।"}
	}
	// Smooth eased scroll (v7.26): chunks sum exactly to delta;
	// foreground rechecked between chunks, user takeover pauses.
	CompanionEvent(cx, cy, "pulse")
	for _, chunk := range ScrollChunks(delta) {
		if foregroundHwnd() != fgAtEntry {
			return ActionResult{OK: false, Action: "scroll",
				Message:   "The screen changed while scrolling, so I stopped.",
				MessageBN: "স্ক্রলের মাঝে স্ক্রিন বদলে গেছে, তাই থামলাম।"}
		}
		in := makeMouseInput(mouseInput{MouseData: uint32(int32(chunk)), Flags: mouseEventWheel})
		sent, _, _ := procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
		if int(sent) != 1 {
			return ActionResult{OK: false, Action: "scroll", Message: "Scroll was blocked by Windows.", MessageBN: "উইন্ডোজ স্ক্রল আটকে দিয়েছে।"}
		}
		time.Sleep(28 * time.Millisecond)
	}
	return ActionResult{
		OK:        true,
		Action:    "scroll",
		Message:   fmt.Sprintf("Scrolled %d.", delta),
		MessageBN: fmt.Sprintf("%d স্ক্রল করা হয়েছে।", delta),
	}
}

// TypeText sends Unicode keystrokes (works for both English and Bangla text!).
const maxTypeRunes = 2000

func TypeText(text string) ActionResult {
	fgAtEntry := foregroundHwnd()
	if fg := windowTitle(fgAtEntry); IsOwnTitle(fg) {
		return ActionResult{OK: false, Action: "type",
			Message:   "Typing would go into Orbital itself. Click the target window first, then ask again.",
			MessageBN: "টাইপ অরবিটালেই যাবে। আগে টার্গেট উইন্ডোতে ক্লিক করুন, তারপর আবার বলুন।"}
	}
	if r := []rune(text); len(r) > maxTypeRunes {
		text = string(r[:maxTypeRunes])
	}
	if text == "" {
		return ActionResult{OK: false, Action: "type", Message: "Empty text", MessageBN: "কোনো টেক্সট নেই"}
	}
	units := utf16.Encode([]rune(text))
	if len(units) == 0 {
		return ActionResult{OK: false, Action: "type", Message: "Empty text", MessageBN: "কোনো টেক্সট নেই"}
	}
	inputs := make([]winInput, 0, len(units)*2)
	for _, u := range units {
		if u == '\r' {
			continue
		}
		if u == '\n' {
			// Enter key press
			var down, up keybdInput
			down.Vk = 0x0D
			up.Vk = 0x0D
			up.Flags = keyEventKeyUp
			inputs = append(inputs, makeKeyInput(down), makeKeyInput(up))
			continue
		}
		var down, up keybdInput
		down.Scan = u
		down.Flags = keyEventUnicode
		up.Scan = u
		up.Flags = keyEventUnicode | keyEventKeyUp
		inputs = append(inputs, makeKeyInput(down), makeKeyInput(up))
	}
	if foregroundHwnd() != fgAtEntry {
		return ActionResult{OK: false, Action: "type",
			Message:   "The focused window changed before typing, so I did not type.",
			MessageBN: "টাইপের আগে উইন্ডো বদলে গেছে, তাই টাইপ করিনি।"}
	}
	if len(inputs) > 0 {
		sent, _, _ := procSendInput.Call(
			uintptr(len(inputs)),
			uintptr(unsafe.Pointer(&inputs[0])),
			unsafe.Sizeof(inputs[0]),
		)
		if int(sent) != len(inputs) {
			return ActionResult{OK: false, Action: "type",
				Message:   fmt.Sprintf("Typing blocked or partial (%d/%d events sent).", sent, len(inputs)),
				MessageBN: "টাইপ আটকে গেছে বা আংশিক হয়েছে।"}
		}
	}
	return ActionResult{
		OK:        true,
		Action:    "type",
		Message:   fmt.Sprintf("Typed %d characters.", len([]rune(text))),
		MessageBN: fmt.Sprintf("%d টি অক্ষর টাইপ করা হয়েছে।", len([]rune(text))),
	}
}

func makeKeyInput(ki keybdInput) winInput {
	var in winInput
	in.Type = inputKeyboard
	*(*keybdInput)(unsafe.Pointer(&in.Data[0])) = ki
	return in
}

var vkMap = map[string]byte{
	"ctrl": 0x11, "control": 0x11,
	"alt": 0x12, "menu": 0x12,
	"shift": 0x10,
	"win":   0x5B, "super": 0x5B, "meta": 0x5B,
	"enter": 0x0D, "return": 0x0D,
	"esc": 0x1B, "escape": 0x1B,
	"tab":       0x09,
	"space":     0x20,
	"backspace": 0x08, "back": 0x08,
	"delete": 0x2E, "del": 0x2E,
	"up": 0x26, "down": 0x28, "left": 0x25, "right": 0x27,
	"home": 0x24, "end": 0x23, "pgup": 0x21, "pgdn": 0x22,
	"printscreen": 0x2C, "prtsc": 0x2C,
	"f1": 0x70, "f2": 0x71, "f3": 0x72, "f4": 0x73,
	"f5": 0x74, "f6": 0x75, "f7": 0x76, "f8": 0x77,
	"f9": 0x78, "f10": 0x79, "f11": 0x7A, "f12": 0x7B,
	"plus": 0xBB, "minus": 0xBD, // VK_OEM_PLUS / VK_OEM_MINUS
	"period": 0xBE, "comma": 0xBC, "slash": 0xBF, "semicolon": 0xBA,
}

func resolveVK(name string) byte {
	k := strings.ToLower(strings.TrimSpace(name))
	if vk, ok := vkMap[k]; ok {
		return vk
	}
	if len(k) == 1 {
		ch := k[0]
		if ch >= 'a' && ch <= 'z' {
			return ch - 'a' + 'A'
		}
		if ch >= '0' && ch <= '9' {
			return ch
		}
	}
	return 0
}

// PressHotkey sends a combination like "ctrl+c", "alt+tab", "win+d".
// Strict allowlist parsing (security.ParseHotkey): malformed/unknown combos
// are rejected whole, never partially executed by dropping unknown parts.
func PressHotkey(combo string) ActionResult {
	fgAtEntry := foregroundHwnd()
	if fg := windowTitle(fgAtEntry); IsOwnTitle(fg) {
		return ActionResult{OK: false, Action: "hotkey", Message: "Hotkey would go into Orbital itself. Click the target window first.", MessageBN: "হটকি অরবিটালেই যাবে। আগে টার্গেট উইন্ডোতে ক্লিক করুন।"}
	}
	keys, canon, err := security.ParseHotkey(combo)
	if err != nil {
		return ActionResult{OK: false, Action: "hotkey", Message: "Invalid hotkey blocked: " + combo, MessageBN: "ভুল হটকি আটকানো হয়েছে: " + combo}
	}
	var vks []byte
	for _, k := range keys {
		vk := resolveVK(k)
		if vk == 0 {
			return ActionResult{OK: false, Action: "hotkey", Message: "Invalid hotkey blocked: " + combo, MessageBN: "ভুল হটকি আটকানো হয়েছে: " + combo}
		}
		vks = append(vks, vk)
	}
	combo = canon
	if foregroundHwnd() != fgAtEntry {
		return ActionResult{OK: false, Action: "hotkey",
			Message:   "The focused window changed before the hotkey, so I did not press it.",
			MessageBN: "হটকির আগে উইন্ডো বদলে গেছে, তাই চাপিনি।"}
	}
	inputs := make([]winInput, 0, len(vks)*2)
	for _, vk := range vks {
		inputs = append(inputs, makeKeyInput(keybdInput{Vk: uint16(vk)}))
	}
	for i := len(vks) - 1; i >= 0; i-- {
		inputs = append(inputs, makeKeyInput(keybdInput{Vk: uint16(vks[i]), Flags: keyEventKeyUp}))
	}
	sent, _, _ := procSendInput.Call(uintptr(len(inputs)),
		uintptr(unsafe.Pointer(&inputs[0])), unsafe.Sizeof(inputs[0]))
	if int(sent) != len(inputs) {
		return ActionResult{OK: false, Action: "hotkey",
			Message:   "Hotkey was blocked by Windows (SendInput refused). The target window may be running as administrator.",
			MessageBN: "উইন্ডোজ হটকি আটকে দিয়েছে। টার্গেট উইন্ডো অ্যাডমিন হিসেবে চলতে পারে।"}
	}
	return ActionResult{
		OK:        true,
		Action:    "hotkey",
		Message:   "Pressed hotkey " + strings.ToUpper(combo) + ".",
		MessageBN: strings.ToUpper(combo) + " হটকি চাপা হয়েছে।",
	}
}

func MediaKey(action string) ActionResult {
	var vk uintptr
	var en, bn string
	switch strings.ToLower(action) {
	case "vol_up", "volume_up":
		vk, en, bn = vkVolumeUp, "Volume increased.", "ভলিউম বাড়ানো হয়েছে।"
		for i := 0; i < 4; i++ {
			ins := []winInput{makeKeyInput(keybdInput{Vk: uint16(vk)}), makeKeyInput(keybdInput{Vk: uint16(vk), Flags: keyEventKeyUp})}
			sent, _, _ := procSendInput.Call(2, uintptr(unsafe.Pointer(&ins[0])), unsafe.Sizeof(ins[0]))
			if int(sent) != 2 {
				return ActionResult{OK: false, Action: "media", Message: "Volume key was blocked by Windows.", MessageBN: "উইন্ডোজ ভলিউম কি আটকে দিয়েছে।"}
			}
		}
		return ActionResult{OK: true, Action: "media", Message: en, MessageBN: bn}
	case "vol_down", "volume_down":
		vk, en, bn = vkVolumeDown, "Volume decreased.", "ভলিউম কমানো হয়েছে।"
		for i := 0; i < 4; i++ {
			ins := []winInput{makeKeyInput(keybdInput{Vk: uint16(vk)}), makeKeyInput(keybdInput{Vk: uint16(vk), Flags: keyEventKeyUp})}
			sent, _, _ := procSendInput.Call(2, uintptr(unsafe.Pointer(&ins[0])), unsafe.Sizeof(ins[0]))
			if int(sent) != 2 {
				return ActionResult{OK: false, Action: "media", Message: "Volume key was blocked by Windows.", MessageBN: "উইন্ডোজ ভলিউম কি আটকে দিয়েছে।"}
			}
		}
		return ActionResult{OK: true, Action: "media", Message: en, MessageBN: bn}
	case "mute":
		vk, en, bn = vkVolumeMute, "Audio mute toggled.", "অডিও মিউট টগল করা হয়েছে।"
	case "play_pause":
		vk, en, bn = vkMediaPlayPause, "Media play/pause toggled.", "মিডিয়া প্লে/পজ টগল করা হয়েছে।"
	case "next":
		vk, en, bn = vkMediaNext, "Skipped to next track.", "পরবর্তী ট্র্যাকে যাওয়া হয়েছে।"
	case "prev":
		vk, en, bn = vkMediaPrev, "Returned to previous track.", "আগের ট্র্যাকে যাওয়া হয়েছে।"
	default:
		return ActionResult{OK: false, Action: "media", Message: "Unknown media action", MessageBN: "অজানা মিডিয়া অ্যাকশন"}
	}
	inputs := []winInput{makeKeyInput(keybdInput{Vk: uint16(vk)}), makeKeyInput(keybdInput{Vk: uint16(vk), Flags: keyEventKeyUp})}
	sent, _, _ := procSendInput.Call(uintptr(len(inputs)), uintptr(unsafe.Pointer(&inputs[0])), unsafe.Sizeof(inputs[0]))
	if int(sent) != len(inputs) {
		return ActionResult{OK: false, Action: "media", Message: "Media key was blocked by Windows.", MessageBN: "উইন্ডোজ মিডিয়া কি আটকে দিয়েছে।"}
	}
	return ActionResult{OK: true, Action: "media", Message: en, MessageBN: bn}
}

func LockScreen() ActionResult {
	if r, _, _ := procLockWorkStation.Call(); r == 0 {
		return ActionResult{OK: false, Action: "lock", Message: "Windows refused to lock.", MessageBN: "উইন্ডোজ লক করতে দেয়নি।"}
	}
	return ActionResult{OK: true, Action: "lock", Message: "Laptop locked.", MessageBN: "ল্যাপটপ লক করা হয়েছে।"}
}

// SaveScreenshot saves the current screen JPEG to the user's Desktop.
func SaveScreenshot() (string, error) {
	return SaveScreenshotSafe()
}

// OpenTarget opens an application name, file path, or URL cleanly with ShellExecuteW.
func OpenTarget(target string) ActionResult {
	t := strings.TrimSpace(target)
	if t == "" {
		return ActionResult{OK: false, Action: "open", Message: "Nothing specified to open.", MessageBN: "খোলার জন্য কিছু নির্দিষ্ট করা হয়নি।"}
	}

	aliases := map[string]string{
		"notepad":       "notepad.exe",
		"calculator":    "calc.exe",
		"calc":          "calc.exe",
		"explorer":      "explorer.exe",
		"files":         "explorer.exe",
		"file explorer": "explorer.exe",
		"cmd":           "cmd.exe",
		"terminal":      "wt.exe",
		"powershell":    "powershell.exe",
		"paint":         "mspaint.exe",
		"task manager":  "taskmgr.exe",
		"taskmgr":       "taskmgr.exe",
		"settings":      "ms-settings:",
		"chrome":        "chrome.exe",
		"edge":          "msedge.exe",
		"browser":       "https://www.google.com",
		"youtube":       "https://www.youtube.com",
		"gmail":         "https://mail.google.com",
		"muse":          "https://muse.ai",
		"vscode":        "code",
		"vs code":       "code",
		"word":          "winword.exe",
		"excel":         "excel.exe",
		"spotify":       "spotify:",
		"camera":        "microsoft.windows.camera:",
		"snipping":      "ms-screenclip:",
		"screenshot":    "ms-screenclip:",
		"capcut":        "CapCut.exe",
		"telegram":      "Telegram.exe",
		"discord":       "Discord.exe",
		"zoom":          "Zoom.exe",
		"vlc":           "vlc.exe",
		"firefox":       "firefox.exe",
		"brave":         "brave.exe",
		"downloads":     "shell:Downloads",
		"documents":     "shell:Personal",
		"control panel": "control.exe",
		"photoshop":     "photoshop.exe", "premiere": "Adobe Premiere Pro.exe",
		"illustrator": "Illustrator.exe", "powerpoint": "powerpnt.exe",
		"whatsapp": "whatsapp:", "canva": "https://www.canva.com",
		"figma": "https://www.figma.com", "obs": "obs64.exe",
		"notion": "https://www.notion.so", "slack": "slack.exe",
		"opera": "opera.exe", "teams": "ms-teams:",
		"sticky notes": `shell:AppsFolder\Microsoft.MicrosoftStickyNotes_8wekyb3d8bbwe!App`,
		"media player": "wmplayer.exe", "winrar": "WinRAR.exe",
		"calendar": "outlookcal:", "mail": "outlookmail:",
		"photos": "ms-photos:", "store": "ms-windows-store:",
		"microsoft store": "ms-windows-store:", "clock": "ms-clock:",
	}
	// v6.5 private/incognito window: try installed browsers in order.
	// v7.2: "<browser>-private:<https-url>" carries the URL INTO the
	// private window (private search), never a normal window.
	privateURL := ""
	if i := strings.Index(strings.ToLower(t), "-private:"); i >= 0 {
		privateURL = t[i+len("-private:"):]
		t = t[:i+len("-private")]
		if !strings.HasPrefix(strings.ToLower(privateURL), "https://") ||
			strings.ContainsAny(privateURL, " \t\r\n\"'<>`") {
			return ActionResult{OK: false, Action: "open", Message: "Invalid private-window URL.", MessageBN: "প্রাইভেট উইন্ডোর ঠিকানা ঠিক নয়।"}
		}
	}
	if strings.HasSuffix(strings.ToLower(t), "-private") {
		cands := []struct{ file, params string }{
			{"chrome.exe", "--incognito"}, {"msedge.exe", "--inprivate"},
			{"brave.exe", "--incognito"}, {"firefox.exe", "-private-window"},
		}
		switch strings.ToLower(t) {
		case "chrome-private":
			cands = cands[:1]
		case "edge-private":
			cands = cands[1:2]
		case "brave-private":
			cands = cands[2:3]
		case "firefox-private":
			cands = cands[3:]
		}
		for _, c := range cands {
			params := c.params
			if privateURL != "" {
				params = c.params + " " + privateURL
			}
			verbPtr, _ := syscall.UTF16PtrFromString("open")
			filePtr, _ := syscall.UTF16PtrFromString(c.file)
			paramsPtr, _ := syscall.UTF16PtrFromString(params)
			ret, _, _ := procShellExecuteW.Call(0, uintptr(unsafe.Pointer(verbPtr)), uintptr(unsafe.Pointer(filePtr)), uintptr(unsafe.Pointer(paramsPtr)), 0, 1)
			if ret > 32 {
				return ActionResult{OK: true, Action: "open", Message: "Opened private window in browser.", MessageBN: "ব্রাউজারে প্রাইভেট উইন্ডো খোলা হয়েছে।"}
			}
		}
		return ActionResult{OK: false, Action: "open", Message: "Could not open a private window: no supported browser found.", MessageBN: "প্রাইভেট উইন্ডো খোলা যায়নি: সমর্থিত ব্রাউজার পাওয়া যায়নি।"}
	}
	resolved := t
	if mapped, ok := aliases[strings.ToLower(t)]; ok {
		resolved = mapped
	} else if found := findUserFile(t); found != "" {
		// Bare filename ("report.pdf", "my notes.docx"): find it in
		// Downloads/Documents/Desktop/Home and open the real path,
		// instead of ShellExecute failing and the direct-launch
		// fallback refusing a "non-bare program" (v7.28.3).
		resolved = found
	}
	// Deep Windows pages carry arguments: "control.exe /name
	// Microsoft.NetworkAndSharingCenter", "perfmon /rel", "rundll32 ...".
	// Split a known launcher exe from its arguments for ShellExecuteW.
	file, params := resolved, ""
	if i := strings.Index(resolved, " "); i > 0 {
		head := strings.ToLower(resolved[:i])
		if strings.HasSuffix(head, ".exe") || strings.HasSuffix(head, ".cpl") || strings.HasSuffix(head, ".msc") {
			file, params = resolved[:i], strings.TrimSpace(resolved[i+1:])
		}
	}

	verbPtr, _ := syscall.UTF16PtrFromString("open")
	filePtr, _ := syscall.UTF16PtrFromString(file)
	var paramsPtr *uint16
	if params != "" {
		paramsPtr, _ = syscall.UTF16PtrFromString(params)
	}
	ret, _, _ := procShellExecuteW.Call(0, uintptr(unsafe.Pointer(verbPtr)), uintptr(unsafe.Pointer(filePtr)), uintptr(unsafe.Pointer(paramsPtr)), 0, 1)
	if ret <= 32 {
		// No-shell fallback for apps on PATH (v7.0 audit S2): the old
		// `cmd /c start` fallback re-parsed unescaped caller text in
		// cmd.exe (&, |, %VAR% smuggling). Only a validated bare
		// program name resolving to a real .exe/.com is exec'd
		// directly; anything else fails honestly.
		if err := launchDirectValidated(file, params); err != nil {
			return ActionResult{
				OK:        false,
				Action:    "open",
				Message:   fmt.Sprintf("Could not open %s: %v", t, err),
				MessageBN: fmt.Sprintf("%s খোলা যায়নি: %v", t, err),
			}
		}
	}

	// Honest verify: wait briefly, check a matching/foreground window.
	needle := strings.ToLower(strings.Fields(t)[0])
	needle = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(needle, ".exe"), ".cpl"), ".msc")
	for i := 0; i < 14; i++ {
		time.Sleep(100 * time.Millisecond)
		fg := strings.ToLower(windowTitle(foregroundHwnd()))
		if fg != "" && !IsOwnTitle(windowTitle(foregroundHwnd())) && (strings.Contains(fg, needle) || strings.HasPrefix(resolved, "http") || strings.HasPrefix(resolved, "ms-") || strings.HasPrefix(resolved, "shell:")) {
			return ActionResult{OK: true, Action: "open", Outcome: OutcomeSucceeded, Message: fmt.Sprintf("Opened %s.", t), MessageBN: fmt.Sprintf("%s খোলা হয়েছে।", t)}
		}
		for _, w := range ListWindows() {
			if strings.Contains(strings.ToLower(w.Title), needle) {
				return ActionResult{OK: true, Action: "open", Outcome: OutcomeSucceeded, Message: fmt.Sprintf("Opened %s.", t), MessageBN: fmt.Sprintf("%s খোলা হয়েছে।", t)}
			}
		}
	}
	return ActionResult{OK: true, Action: "open",
		Message:   fmt.Sprintf("Launched %s, but I could not verify it came to the front. Check the taskbar.", t),
		MessageBN: fmt.Sprintf("%s চালু করেছি, কিন্তু সামনে এসেছে কিনা নিশ্চিত হতে পারিনি। টাস্কবার দেখুন।", t)}
}

// launchDirectValidated execs a PATH program without any shell:
// validated bare name, .exe/.com only, metachar-free argv.
func launchDirectValidated(file, params string) error {
	args, err := ValidateDirectLaunch(file, params)
	if err != nil {
		return err
	}
	path, err := exec.LookPath(file)
	if err != nil {
		return err
	}
	if !DirectLaunchExtOK(path) {
		return fmt.Errorf("%s is a script shim, not a direct executable", file)
	}
	cmd := exec.Command(path, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Start()
}

// RunShell executes a PowerShell command silently and returns output (gated by Safe Mode in brain/API).
func RunShell(command string) ActionResult {
	c := strings.TrimSpace(command)
	if c == "" {
		return ActionResult{OK: false, Action: "shell", Message: "Empty command", MessageBN: "খালি কমান্ড"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", c)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := runBounded(cmd, 64<<10)
	if ctx.Err() == context.DeadlineExceeded {
		return ActionResult{OK: false, Action: "shell", Message: "Command timed out after 30s.", MessageBN: "কমান্ড ৩০ সেকেন্ডে শেষ হয়নি।", Output: truncateOut(string(out))}
	}
	text := truncateOut(string(out))
	if err != nil {
		return ActionResult{
			OK:        false,
			Action:    "shell",
			Message:   fmt.Sprintf("Command failed: %v", err),
			MessageBN: fmt.Sprintf("কমান্ড ব্যর্থ হয়েছে: %v", err),
			Output:    text,
		}
	}
	return ActionResult{
		OK:        true,
		Action:    "shell",
		Message:   "Command executed.",
		MessageBN: "কমান্ড সম্পন্ন হয়েছে।",
		Output:    text,
	}
}

// SetClipboard writes UTF-16 text to the Windows clipboard.
func SetClipboard(text string) error {
	if r, _, _ := procOpenClipboard.Call(0); r == 0 {
		return fmt.Errorf("OpenClipboard failed")
	}
	defer procCloseClipboard.Call()
	_, _, _ = procEmptyClipboard.Call()

	u := utf16.Encode([]rune(text + "\x00"))
	byteLen := uintptr(len(u) * 2)
	hMem, _, _ := procGlobalAlloc.Call(gmemMoveable, byteLen)
	if hMem == 0 {
		return fmt.Errorf("GlobalAlloc failed")
	}
	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		_, _, _ = procGlobalFree.Call(hMem)
		return fmt.Errorf("GlobalLock failed")
	}
	_, _, _ = procRtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&u[0])), byteLen)
	_, _, _ = procGlobalUnlock.Call(hMem)
	if r, _, _ := procSetClipboardData.Call(cfUnicodeText, hMem); r == 0 {
		return fmt.Errorf("SetClipboardData failed")
	}
	return nil
}

// GetClipboard reads UTF-16 text from the Windows clipboard.
func GetClipboard() string {
	if r, _, _ := procOpenClipboard.Call(0); r == 0 {
		return ""
	}
	defer procCloseClipboard.Call()
	hMem, _, _ := procGetClipboardData.Call(cfUnicodeText)
	if hMem == 0 {
		return ""
	}
	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		return ""
	}
	defer procGlobalUnlock.Call(hMem)
	length, _, _ := procLstrlenW.Call(ptr)
	if length == 0 {
		return ""
	}
	if length > 65536 {
		length = 65536
	}
	out := make([]uint16, length)
	_, _, _ = procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&out[0])), ptr, length*2)
	return syscall.UTF16ToString(out)
}

// findUserFile resolves a bare filename (no path separators) in the
// usual user folders. Returns "" when not found / not a bare name.
func findUserFile(name string) string {
	if name == "" || strings.ContainsAny(name, `\/`) || !strings.Contains(name, ".") {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	for _, dir := range []string{"Downloads", "Documents", "Desktop", ""} {
		cand := home
		if dir != "" {
			cand = home + string(os.PathSeparator) + dir
		}
		cand += string(os.PathSeparator) + name
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	return ""
}
