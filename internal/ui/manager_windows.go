//go:build windows

package ui

// Windows implementation: stdlib syscall + unsafe only, zero new deps.
//
// - Hidden host window owns the message loop (dedicated OS thread),
// Ctrl+Shift+Space global hotkey, and the tray icon + right-click menu
// (Show / Hide, Settings, Quit).
// - Full-screen layered click-through overlay draws circle/arrow/note/
// label/number badges/blue triangular own-pointer with GDI. It is
// WS_EX_TRANSPARENT (clicks pass through), topmost, never activates,
// and always shows in capture/share.
// - The Edge app window is restyled into the floating pill: frameless
// (WS_POPUP), always-on-top, tool-window (no taskbar button),
// visible in capture/share, docked top-center, draggable via MovePill
// with top-zone snapping, resizable per PillState.
// - Esc-Esc emergency stop via a low-level keyboard hook that ONLY
// compares the virtual-key code against VK_ESCAPE: no other key is
// read, recorded, logged, or swallowed (CallNextHookEx always runs),
// and presses are ignored while the user is typing in Orbital
// (SetTyping). The hook is removed on Close.

import (
	"errors"
	"fmt"
	"image"
	"log"
	"math"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	dwmapi   = syscall.NewLazyDLL("dwmapi.dll")

	procRegisterClassExW         = user32.NewProc("RegisterClassExW")
	procCreateWindowExW          = user32.NewProc("CreateWindowExW")
	procDefWindowProcW           = user32.NewProc("DefWindowProcW")
	procDestroyWindow            = user32.NewProc("DestroyWindow")
	procShowWindow               = user32.NewProc("ShowWindow")
	procSetWindowPos             = user32.NewProc("SetWindowPos")
	procGetWindowRect            = user32.NewProc("GetWindowRect")
	procGetWindowLongPtrW        = user32.NewProc("GetWindowLongPtrW")
	procSetWindowLongPtrW        = user32.NewProc("SetWindowLongPtrW")
	procSetWindowDisplayAffinity = user32.NewProc("SetWindowDisplayAffinity")
	procSetLayeredWindowAttrs    = user32.NewProc("SetLayeredWindowAttributes")
	procRegisterHotKey           = user32.NewProc("RegisterHotKey")
	procUnregisterHotKey         = user32.NewProc("UnregisterHotKey")
	procGetMessageW              = user32.NewProc("GetMessageW")
	procTranslateMessage         = user32.NewProc("TranslateMessage")
	procDispatchMessageW         = user32.NewProc("DispatchMessageW")
	procPostMessageW             = user32.NewProc("PostMessageW")
	procPostQuitMessage          = user32.NewProc("PostQuitMessage")
	procInvalidateRect           = user32.NewProc("InvalidateRect")
	procBeginPaint               = user32.NewProc("BeginPaint")
	procEndPaint                 = user32.NewProc("EndPaint")
	procFillRect                 = user32.NewProc("FillRect")
	procGetSystemMetrics         = user32.NewProc("GetSystemMetrics")
	procEnumWindows              = user32.NewProc("EnumWindows")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procGetWindowTextLengthW     = user32.NewProc("GetWindowTextLengthW")
	procGetWindowTextW           = user32.NewProc("GetWindowTextW")
	procGetCursorPos             = user32.NewProc("GetCursorPos")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	procGetClassNameW            = user32.NewProc("GetClassNameW")
	procGetDpiForWindow          = user32.NewProc("GetDpiForWindow")
	procIsZoomed                 = user32.NewProc("IsZoomed")
	procIsIconic                 = user32.NewProc("IsIconic")
	procIsWindow                 = user32.NewProc("IsWindow")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procCreatePopupMenu          = user32.NewProc("CreatePopupMenu")
	procAppendMenuW              = user32.NewProc("AppendMenuW")
	procTrackPopupMenu           = user32.NewProc("TrackPopupMenu")
	procDestroyMenu              = user32.NewProc("DestroyMenu")
	procDwmSetWindowAttribute    = dwmapi.NewProc("DwmSetWindowAttribute")
	procCreateRoundRectRgn       = gdi32.NewProc("CreateRoundRectRgn")
	procCreateEllipticRgn        = gdi32.NewProc("CreateEllipticRgn")
	procSetWindowRgn             = user32.NewProc("SetWindowRgn")
	procLoadIconW                = user32.NewProc("LoadIconW")
	procLoadCursorW              = user32.NewProc("LoadCursorW")
	procSetWindowsHookExW        = user32.NewProc("SetWindowsHookExW")
	procUnhookWindowsHookEx      = user32.NewProc("UnhookWindowsHookEx")
	procCallNextHookEx           = user32.NewProc("CallNextHookEx")
	procSetTimer                 = user32.NewProc("SetTimer")
	procRegisterWindowMessageW   = user32.NewProc("RegisterWindowMessageW")
	procBringWindowToTop         = user32.NewProc("BringWindowToTop")
	procCallWindowProcW          = user32.NewProc("CallWindowProcW")
	procSystemParametersInfoW    = user32.NewProc("SystemParametersInfoW")
	procMonitorFromWindow        = user32.NewProc("MonitorFromWindow")
	procGetMonitorInfoW          = user32.NewProc("GetMonitorInfoW")
	procKillTimer                = user32.NewProc("KillTimer")
	procDrawTextW                = user32.NewProc("DrawTextW")
	procGetModuleHandleW         = kernel32.NewProc("GetModuleHandleW")
	procGetCurrentThreadID       = kernel32.NewProc("GetCurrentThreadId")
	procShellNotifyIconW         = shell32.NewProc("Shell_NotifyIconW")
	procCreateSolidBrush         = gdi32.NewProc("CreateSolidBrush")
	procCreatePen                = gdi32.NewProc("CreatePen")
	procSelectObject             = gdi32.NewProc("SelectObject")
	procDeleteObject             = gdi32.NewProc("DeleteObject")
	procGetStockObject           = gdi32.NewProc("GetStockObject")
	procEllipse                  = gdi32.NewProc("Ellipse")
	procRectangle                = gdi32.NewProc("Rectangle")
	procRoundRect                = gdi32.NewProc("RoundRect")
	procMoveToEx                 = gdi32.NewProc("MoveToEx")
	procLineTo                   = gdi32.NewProc("LineTo")
	procPolygon                  = gdi32.NewProc("Polygon")
	procSetTextColor             = gdi32.NewProc("SetTextColor")
	procSetBkMode                = gdi32.NewProc("SetBkMode")
	procCreateFontW              = gdi32.NewProc("CreateFontW")
)

const (
	llkhfInjected    = 0x10
	wmKeyUp          = 0x0101
	wmSysKeyUp       = 0x0105
	wmDestroy        = 0x0002
	wmPaint          = 0x000F
	wmEraseBkgnd     = 0x0014
	wmTimer          = 0x0113
	wmHotkey         = 0x0312
	wmKeyDown        = 0x0100
	wmSysKeyDown     = 0x0104
	wmLButtonUp      = 0x0202
	wmRButtonUp      = 0x0205
	wmContextMenu    = 0x007B
	wmApp            = 0x8000
	wmTrayIcon       = wmApp + 1
	wmCloseManager   = wmApp + 2
	wmOverlayRefresh = wmApp + 3

	wsPopup         = 0x80000000
	wsVisible       = 0x10000000
	wsCaption       = 0x00C00000
	wsThickFrame    = 0x00040000
	wsMinimizeBox   = 0x00020000
	wsMaximizeBox   = 0x00010000
	wsSysMenu       = 0x00080000
	wsExTopmost     = 0x00000008
	wsExToolWindow  = 0x00000080
	wsExAppWindow   = 0x00040000
	wsExLayered     = 0x00080000
	wsExTransparent = 0x00000020
	wsExNoActivate  = 0x08000000

	gwlStyle   = -16
	gwlExStyle = -20

	swHide     = 0
	swMinimize = 6 // SW_MINIMIZE: real minimize to taskbar
	swShowNA   = 8
	swRestore  = 9

	wmClose        = 0x0010
	gwlWndProc     = -4
	spiGetWorkArea = 0x0030

	swpNoSize       = 0x0001
	swpNoMove       = 0x0002
	swpNoActivate   = 0x0010
	swpFrameChanged = 0x0020
	swpShowWindow   = 0x0040

	wdaNone     = 0x00000000 // WDA_NONE: window shows in screenshots/screen share
	lwaColorKey = 0x00000001

	modControl  = 0x0002
	modShift    = 0x0004
	modNoRepeat = 0x4000
	vkSpace     = 0x20
	vkEscape    = 0x1B
	hotkeyID    = 1

	smCXScreen  = 0
	smCYScreen  = 1
	smXVirtual  = 76
	smYVirtual  = 77
	smCXVirtual = 78
	smCYVirtual = 79

	nimAdd    = 0
	nimDelete = 2
	nifMsg    = 0x01
	nifIcon   = 0x02
	nifTip    = 0x04

	mfString    = 0x0000
	mfSeparator = 0x0800
	tpmRightBtn = 0x0002
	tpmReturn   = 0x0100

	menuShow     = 1001
	menuSettings = 1002
	menuQuit     = 1003
	menuReset    = 1004

	whKeyboardLL  = 13
	whMouseLL     = 14
	wmLButtonDown = 0x0201
	wmRButtonDown = 0x0204
	overlayTimer  = 1

	// COLORREF is 0x00BBGGRR.
	colorKeyMagenta = 0x00FF00FF // transparent via LWA_COLORKEY
	colorAccent     = 0x00FF5C7C // violet RGB(124,92,255)
	colorCyan       = 0x00FFC840 // RGB(64,200,255)
	colorPointer    = 0x00EB6325 // blue #2563EB RGB(37,99,235): pointer + number badges
	colorWhite      = 0x00FFFFFF
	colorNoteBG     = 0x00261A18 // RGB(24,26,38)

	nullBrush     = 5
	transparentBk = 1
	dtWordBreak   = 0x0010
	dtLeft        = 0x0000
	dtCenter      = 0x0001
	dtVCenter     = 0x0004
	dtSingleLine  = 0x0020
	dtNoPrefix    = 0x0800
	dtEndEllipsis = 0x8000
)

var taskbarCreatedMsg uint32 // Explorer restart: re-add tray icon

var hwndTopmost = ^uintptr(0)   // HWND_TOPMOST (-1)
var hwndNoTopmost = ^uintptr(1) // HWND_NOTOPMOST (-2)

// zOrderForState: floating states pin topmost; the big normal
// window explicitly leaves the topmost band.
func zOrderForState(state PillState) uintptr {
	if ZOrderFor(state) == ZOrderNoTopmost {
		return hwndNoTopmost
	}
	return hwndTopmost
}

// syscall.NewCallback slots are a scarce process-wide budget: create each
// callback ONCE at package level, never per window/hook/enumeration.
var (
	wndProcCB      = syscall.NewCallback(wndProc)
	keyboardHookCB = syscall.NewCallback(keyboardHookProc)
	mouseHookCB    = syscall.NewCallback(mouseHookProc)
	enumWindowsCB  = syscall.NewCallback(enumWindowsProc)
)

type point struct{ X, Y int32 }
type rect struct{ Left, Top, Right, Bottom int32 }

type msg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
	Private uint32
}

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type paintStruct struct {
	Hdc       uintptr
	Erase     int32
	RcPaint   rect
	Restore   int32
	IncUpdate int32
	Reserved  [32]byte
}

type notifyIconData struct {
	Size            uint32
	Hwnd            uintptr
	ID              uint32
	Flags           uint32
	CallbackMessage uint32
	Icon            uintptr
	Tip             [128]uint16
	State           uint32
	StateMask       uint32
	Info            [256]uint16
	TimeoutOrVer    uint32
	InfoTitle       [64]uint16
	InfoFlags       uint32
	GuidItem        [16]byte
	BalloonIcon     uintptr
}

type kbdLLHook struct {
	VkCode      uint32
	ScanCode    uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

// Only one Manager may be active at a time (global hotkey/hook/tray are
// process-wide resources). WndProc/hook callbacks reach it via activeMgr.
var (
	activeMu  sync.Mutex
	activeMgr *Manager
)

func getActive() *Manager {
	activeMu.Lock()
	defer activeMu.Unlock()
	return activeMgr
}

// Manager is the Windows native layer. Create with NewManager, Start once,
// Close on shutdown. All methods are safe from any goroutine.
type Manager struct {
	cb   Callbacks
	pill *PillMachine
	esc  *EscTracker

	mu              sync.Mutex
	started         bool
	starting        bool // a Start is in flight: concurrent Start waits, never spawns a second loop
	startDone       chan struct{}
	startErr        error
	closed          bool
	hotkeyErr       error
	hostHwnd        uintptr
	overlayHwnd     uintptr
	pillHwnd        uintptr
	hook            uintptr
	mouseHook       uintptr
	guard           CollapseGuards
	loopThread      uint32
	pillAffinity    bool // WDA_NONE (capture-visible) verified on pill HWND
	overlayAffinity bool // ... and on overlay HWND
	originX         int  // virtual-screen origin (overlay offset)
	originY         int
	virtW           int
	virtH           int
	last            OverlayCmd
	hasLast         bool
	done            chan struct{}
	browserPID      uint32 // launched Edge/Chrome PID: only its window is styled
	hidden          bool   // HidePill in effect: restyle loop must not reshow
	fallback        bool   // normal-window fallback (caption kept, no maximize)
	restyleStop     chan struct{}
	restyleRunning  bool
	native          bool // v4: pill HWND is our own WebView2 window
	trayIcon        uintptr
	maximized       bool // manual work-area maximize (big only)
	savedRect       rect // pre-maximize rect, restored on toggle
	hasSavedRect    bool
	minimized       bool    // SW_MINIMIZE in effect (taskbar restore)
	origWndProc     uintptr // subclass: WebView2's own wndproc
	subclassed      bool
	animating       atomic.Bool  // eased morph in flight: enforce loop must not snap intermediates
	allowClose      atomic.Bool  // WM_CLOSE gate: only quit teardown passes
	closeReqSeq     atomic.Int64 // Alt+F4 requests, JS polls + confirms
}

func NewManager(cb Callbacks) *Manager {
	return &Manager{cb: cb, pill: NewPillMachine(PillBig), esc: NewEscTracker()}
}

// Start launches the message loop, hotkey, tray icon, overlay and Esc hook.
// Hotkey/tray failures are non-fatal (see HotkeyError); window-creation
// failure is returned. Idempotent while running.
func (m *Manager) Start() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return ErrClosed
	}
	if m.started {
		m.mu.Unlock()
		return nil
	}
	if m.starting {
		// Concurrent Start: wait for the in-flight one instead of
		// spawning a second message loop / host / overlay / hooks.
		done := m.startDone
		m.mu.Unlock()
		<-done
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.started {
			return nil
		}
		if m.startErr != nil {
			return m.startErr
		}
		return ErrClosed
	}
	m.starting = true
	m.startDone = make(chan struct{})
	startDone := m.startDone
	m.mu.Unlock()
	finish := func(err error) error {
		m.mu.Lock()
		m.starting = false
		m.startErr = err
		m.mu.Unlock()
		close(startDone)
		return err
	}

	activeMu.Lock()
	if activeMgr != nil && activeMgr != m {
		activeMu.Unlock()
		return finish(errors.New("ui: another Manager is already active"))
	}
	activeMgr = m
	activeMu.Unlock()

	ready := make(chan error, 1)
	m.mu.Lock()
	m.done = make(chan struct{})
	done := m.done
	m.mu.Unlock()
	go m.loop(ready, done)
	if err := <-ready; err != nil {
		activeMu.Lock()
		if activeMgr == m {
			activeMgr = nil
		}
		activeMu.Unlock()
		return finish(err)
	}
	m.mu.Lock()
	closed, host := m.closed, m.hostHwnd
	if !closed {
		m.started = true
	}
	m.mu.Unlock()
	if closed {
		// Close raced Start and already returned (started was still
		// false): shut the just-created loop down instead of leaving
		// tray/hotkey/hooks running on a closed manager.
		if host != 0 {
			procPostMessageW.Call(host, wmCloseManager, 0, 0)
		}
		return finish(ErrClosed)
	}
	return finish(nil)
}

// Close removes the hook, hotkey and tray icon and destroys the native
// windows. Idempotent; safe to call from inside a callback (it will not
// wait for the loop in that case).
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	if m.restyleStop != nil {
		close(m.restyleStop)
		m.restyleStop = nil
		m.restyleRunning = false
	}
	started, host, pill, done, loopThread := m.started, m.hostHwnd, m.pillHwnd, m.done, m.loopThread
	m.started = false
	m.mu.Unlock()
	// Always close the pill window too (even if Start never completed):
	// WM_CLOSE to the WebView2 HWND, never leave a zombie pill.
	// open the WM_CLOSE gate first — this is the real quit.
	m.allowClose.Store(true)
	if pill != 0 {
		procPostMessageW.Call(pill, wmClose, 0, 0)
	}
	if host != 0 {
		procPostMessageW.Call(host, wmCloseManager, 0, 0)
	}
	if !started || host == 0 {
		activeMu.Lock()
		if activeMgr == m {
			activeMgr = nil
		}
		activeMu.Unlock()
		return
	}
	tid, _, _ := procGetCurrentThreadID.Call()
	if uint32(tid) != loopThread && done != nil {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	}
}

func (m *Manager) Started() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.started
}

// HotkeyError reports why Ctrl+Shift+Space could not be registered (usually
// another app owns it). The tray icon still works in that case.
func (m *Manager) HotkeyError() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hotkeyErr
}

// SetTyping tells the Esc-Esc tracker the user is typing in Orbital, so Esc
// presses are ignored for emergency-stop purposes.
func (m *Manager) SetTyping(typing bool) { m.esc.SetTyping(typing) }

// SetCollapseGuards records JS-side busy states for outside-click collapse.
func (m *Manager) SetCollapseGuards(g CollapseGuards) {
	m.mu.Lock()
	m.guard = g
	m.mu.Unlock()
}

// CollapseOnOutsideClick collapses expanded -> pill unless guarded,
// with a short smooth resize (height steps) instead of a jump.
func (m *Manager) CollapseOnOutsideClick() bool {
	m.mu.Lock()
	g := m.guard
	m.mu.Unlock()
	if !ShouldCollapseOnOutsideClick(m.pill.State(), g) {
		return false
	}
	if err := m.pill.Transition(PillBar); err != nil {
		return false
	}
	go m.animatePillSize(PillBar)
	return true
}

func (m *Manager) animatePillSize(state PillState) {
	// 5 quick steps toward target height; final applyPillSize is exact.
	// Abort if the state moved on meanwhile (user re-expanded during
	// the ~90ms animation): applying the stale size would shrink the
	// window under the new state until the enforce loop corrected it.
	m.mu.Lock()
	hwnd := m.pillHwnd
	m.mu.Unlock()
	if hwnd == 0 {
		return
	}
	var r rect
	if ok, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r))); ok != 0 {
		startH := int(r.Bottom - r.Top)
		lw, lh := PillSize(state)
		_ = lw
		targetH := lh
		if dpi := windowDPI(hwnd); dpi > 0 {
			targetH = lh * dpi / 96
		}
		for i := 1; i <= 4; i++ {
			if m.pill.State() != state {
				return
			}
			h := startH + (targetH-startH)*i/5
			procSetWindowPos.Call(hwnd, zOrderForState(state),
				uintptr(int64(r.Left)), uintptr(int64(r.Top)),
				uintptr(int64(r.Right-r.Left)), uintptr(int64(h)),
				swpNoActivate|swpFrameChanged)
			time.Sleep(18 * time.Millisecond)
		}
	}
	if m.pill.State() == state {
		m.applyPillSize(state)
	}
}

type msLLHook struct {
	Pt          point
	MouseData   uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

// mouseHookProc: outside-click collapse (expanded/ask, never big) +
// Skydive-style takeover: a real (non-injected) user click outside
// Orbital while the agent is Working fires the Stop latch — user
// took control, Resume is explicit, never auto-retake. Reads click position,
// never swallows the click, ignores injected (agent) clicks.
func mouseHookProc(nCode int32, wParam, lParam uintptr) uintptr {
	m := getActive()
	if m != nil && nCode >= 0 && (wParam == wmLButtonDown || wParam == wmRButtonDown) {
		var ms *msLLHook
		*(*uintptr)(unsafe.Pointer(&ms)) = lParam
		if ms != nil && ms.Flags&llkhfInjected == 0 {
			m.mu.Lock()
			hwnd := m.pillHwnd
			working := m.guard.Working
			m.mu.Unlock()
			if hwnd != 0 {
				var r rect
				if ok, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r))); ok != 0 {
					x, y := ms.Pt.X, ms.Pt.Y
					if x < r.Left || x >= r.Right || y < r.Top || y >= r.Bottom {
						if working {
							m.fire(m.cb.OnStop) // takeover: pause, explicit Resume
						} else if m.pill.State() == PillExpanded || m.pill.State() == PillAsk {
							go m.CollapseOnOutsideClick()
						}
					}
				}
			}
		}
	}
	var hook uintptr
	if m != nil {
		m.mu.Lock()
		hook = m.mouseHook
		m.mu.Unlock()
	}
	r, _, _ := procCallNextHookEx.Call(hook, uintptr(int64(nCode)), wParam, lParam)
	return r
}

func (m *Manager) fire(fn func()) {
	if fn != nil {
		go fn() // never block the message loop / keyboard hook
	}
}

func (m *Manager) loop(ready chan<- error, done chan struct{}) {
	// LockOSThread: RegisterHotKey + the low-level Esc hook + tray all
	// belong to THIS thread, which owns the message loop that receives
	// WM_HOTKEY. Registering from a migrating goroutine loses the hotkey.
	runtime.LockOSThread()
	escDown = false // a key-up missed by a previous manager's hook must not mute Esc-Esc
	defer runtime.UnlockOSThread()
	defer close(done)
	tid, _, _ := procGetCurrentThreadID.Call()
	m.mu.Lock()
	m.loopThread = uint32(tid)
	m.mu.Unlock()

	instance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString("OrbitalNativeV3")
	cursor, _, _ := procLoadCursorW.Call(0, 32512) // IDC_ARROW
	icon, _, _ := procLoadIconW.Call(instance, 1)  // own embedded icon (rsrc id 1)
	if icon == 0 {
		icon, _, _ = procLoadIconW.Call(0, 32512) // IDI_APPLICATION fallback
		log.Printf("ui: own tray icon not found, using system icon")
	}
	m.mu.Lock()
	m.trayIcon = icon
	m.mu.Unlock()
	if name, e := syscall.UTF16PtrFromString("TaskbarCreated"); e == nil {
		if r, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(name))); r != 0 {
			taskbarCreatedMsg = uint32(r)
		}
	}
	wc := wndClassEx{
		Size: uint32(unsafe.Sizeof(wndClassEx{})), WndProc: wndProcCB,
		Instance: instance, Icon: icon, Cursor: cursor, ClassName: className, IconSm: icon,
	}
	if r, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		// 1410 = class already registered (restart within process): fine.
		if errno, ok := err.(syscall.Errno); !ok || errno != 1410 {
			ready <- fmt.Errorf("ui: RegisterClassEx: %v", err)
			return
		}
	}

	hostTitle, _ := syscall.UTF16PtrFromString("OrbitalNativeHost")
	host, _, err := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(hostTitle)), wsPopup, 0, 0, 0, 0, 0, 0, instance, 0)
	if host == 0 {
		ready <- fmt.Errorf("ui: create host window: %v", err)
		return
	}

	ox := metric(smXVirtual)
	oy := metric(smYVirtual)
	vw := metric(smCXVirtual)
	vh := metric(smCYVirtual)
	if vw <= 0 || vh <= 0 {
		ox, oy = 0, 0
		vw, vh = metric(smCXScreen), metric(smCYScreen)
	}
	overlayTitle, _ := syscall.UTF16PtrFromString("OrbitalOverlay")
	// Overlay starts HIDDEN (zero wakeups/compositing while clear);
	// it is shown only while something is drawn.
	overlay, _, err := procCreateWindowExW.Call(
		wsExLayered|wsExTransparent|wsExTopmost|wsExToolWindow|wsExNoActivate,
		uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(overlayTitle)),
		wsPopup, uintptr(int64(ox)), uintptr(int64(oy)),
		uintptr(int64(vw)), uintptr(int64(vh)), 0, 0, instance, 0)
	if overlay == 0 {
		procDestroyWindow.Call(host)
		ready <- fmt.Errorf("ui: create overlay window: %v", err)
		return
	}
	procSetLayeredWindowAttrs.Call(overlay, colorKeyMagenta, 255, lwaColorKey)
	overlayAffinity := includeInCapture(overlay)

	m.mu.Lock()
	m.hostHwnd, m.overlayHwnd = host, overlay
	m.overlayAffinity = overlayAffinity
	m.originX, m.originY, m.virtW, m.virtH = ox, oy, vw, vh
	m.mu.Unlock()

	if r, _, err := procRegisterHotKey.Call(host, hotkeyID,
		modControl|modShift|modNoRepeat, vkSpace); r == 0 {
		m.mu.Lock()
		m.hotkeyErr = fmt.Errorf("ui: Ctrl+Shift+Space unavailable: %v", err)
		m.mu.Unlock()
		log.Printf("ui: hotkey registration failed: %v", err)
	}
	m.tray(nimAdd, host, icon)

	hook, _, herr := procSetWindowsHookExW.Call(whKeyboardLL,
		keyboardHookCB, instance, 0)
	if hook == 0 {
		log.Printf("ui: Esc keyboard hook failed: %v", herr)
	}
	mhook, _, merr := procSetWindowsHookExW.Call(whMouseLL,
		mouseHookCB, instance, 0)
	if mhook == 0 {
		log.Printf("ui: outside-click mouse hook failed: %v", merr)
	}
	m.mu.Lock()
	m.hook = hook // 0 = hook unavailable; Esc-Esc simply won't fire
	m.mouseHook = mhook
	m.mu.Unlock()

	ready <- nil

	var message msg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0)
		if int32(r) <= 0 { // WM_QUIT (0) or error (-1)
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&message)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&message)))
	}

	// Cleanup on the loop thread that owns everything.
	m.mu.Lock()
	hook = m.hook
	mhook = m.mouseHook
	m.hook, m.mouseHook = 0, 0
	m.mu.Unlock()
	if hook != 0 {
		procUnhookWindowsHookEx.Call(hook)
	}
	if mhook != 0 {
		procUnhookWindowsHookEx.Call(mhook)
	}
	procUnregisterHotKey.Call(host, hotkeyID)
	m.tray(nimDelete, host, 0)
	procDestroyWindow.Call(overlay)
	procDestroyWindow.Call(host)
	activeMu.Lock()
	if activeMgr == m {
		activeMgr = nil
	}
	activeMu.Unlock()
}

// longIndex converts a negative GWL_* index to its sign-extended uintptr.
func longIndex(i int) uintptr { return uintptr(int64(i)) }

func metric(index int) int {
	r, _, _ := procGetSystemMetrics.Call(uintptr(index))
	return int(int32(r))
}

func (m *Manager) tray(action uint32, host, icon uintptr) {
	var nid notifyIconData
	nid.Size = uint32(unsafe.Sizeof(nid))
	nid.Hwnd = host
	nid.ID = 1
	nid.Flags = nifMsg | nifIcon | nifTip
	nid.CallbackMessage = wmTrayIcon
	nid.Icon = icon
	tip := utf16.Encode([]rune("Orbital — Ctrl+Shift+Space"))
	copy(nid.Tip[:], tip)
	if r, _, err := procShellNotifyIconW.Call(uintptr(action), uintptr(unsafe.Pointer(&nid))); r == 0 && action == nimAdd {
		log.Printf("ui: tray icon add failed: %v", err)
	}
}

func wndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	m := getActive()
	if m == nil {
		r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
		return r
	}
	if taskbarCreatedMsg != 0 && message == taskbarCreatedMsg {
		// Explorer restarted: tray icon is gone, re-add it.
		m.mu.Lock()
		icon := m.trayIcon
		m.mu.Unlock()
		m.tray(nimAdd, hwnd, icon)
		return 0
	}
	switch message {
	case wmHotkey:
		m.fire(m.cb.OnToggle)
		return 0
	case wmTrayIcon:
		switch uint32(lParam & 0xFFFF) {
		case wmLButtonUp:
			m.fire(m.cb.OnToggle)
		case wmRButtonUp, wmContextMenu:
			m.showTrayMenu(hwnd)
		}
		return 0
	case wmOverlayRefresh:
		m.mu.Lock()
		cmd, has := m.last, m.hasLast
		m.mu.Unlock()
		if has && cmd.Kind != OverlayClear {
			if cmd.DurationMS > 0 {
				procSetTimer.Call(hwnd, overlayTimer, uintptr(cmd.DurationMS), 0)
			}
			procShowWindow.Call(hwnd, swShowNA)
			procInvalidateRect.Call(hwnd, 0, 1)
		} else {
			procKillTimer.Call(hwnd, overlayTimer)
			procShowWindow.Call(hwnd, swHide) // hidden when clear: no compositing cost
		}
		return 0
	case wmTimer:
		if wParam == overlayTimer {
			m.mu.Lock()
			m.last, m.hasLast = OverlayCmd{Kind: OverlayClear}, true
			m.mu.Unlock()
			procKillTimer.Call(hwnd, overlayTimer)
			procShowWindow.Call(hwnd, swHide)
			return 0
		}
	case wmEraseBkgnd:
		m.mu.Lock()
		isOverlay := hwnd == m.overlayHwnd
		m.mu.Unlock()
		if isOverlay {
			return 1 // WM_PAINT fills with the transparent colour key
		}
	case wmPaint:
		m.mu.Lock()
		isOverlay := hwnd == m.overlayHwnd
		m.mu.Unlock()
		if isOverlay {
			m.paintOverlay(hwnd)
			return 0
		}
	case wmCloseManager:
		procPostQuitMessage.Call(0)
		return 0
	case wmDestroy:
		m.mu.Lock()
		isHost := hwnd == m.hostHwnd
		m.mu.Unlock()
		if isHost {
			procPostQuitMessage.Call(0)
		}
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return r
}

func (m *Manager) showTrayMenu(host uintptr) {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)
	add := func(id uintptr, label string) {
		p, _ := syscall.UTF16PtrFromString(label)
		procAppendMenuW.Call(menu, mfString, id, uintptr(unsafe.Pointer(p)))
	}
	// tray labels in the selected language only.
	if m.cb.Language != nil && m.cb.Language() == "bn" {
		add(menuShow, "দেখান / লুকান")
		add(menuSettings, "সেটিংস")
		add(menuReset, "অবস্থান ঠিক করুন")
		procAppendMenuW.Call(menu, mfSeparator, 0, 0)
		add(menuQuit, "পুরো বন্ধ করুন")
	} else {
		add(menuShow, "Show / Hide")
		add(menuSettings, "Settings")
		add(menuReset, "Reset position")
		procAppendMenuW.Call(menu, mfSeparator, 0, 0)
		add(menuQuit, "Quit")
	}
	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(host) // so the menu dismisses on outside click
	cmd, _, _ := procTrackPopupMenu.Call(menu, tpmRightBtn|tpmReturn,
		uintptr(int64(pt.X)), uintptr(int64(pt.Y)), 0, host, 0)
	procPostMessageW.Call(host, 0, 0, 0) // WM_NULL: classic menu-dismiss fix
	switch cmd {
	case menuShow:
		m.fire(m.cb.OnToggle)
	case menuSettings:
		m.fire(m.cb.OnSettings)
	case menuReset:
		m.fire(m.cb.OnReset)
	case menuQuit:
		m.fire(m.cb.OnQuit)
	}
}

// keyboardHookProc: Esc-Esc only. It compares the key code to VK_ESCAPE and
// nothing else; no key is recorded or swallowed.
var escDown bool // key-repeat guard: held Esc fires repeats, count once

func keyboardHookProc(nCode int32, wParam, lParam uintptr) uintptr {
	m := getActive()
	if m != nil && nCode >= 0 {
		var kb *kbdLLHook
		*(*uintptr)(unsafe.Pointer(&kb)) = lParam
		if kb != nil && kb.VkCode == vkEscape && kb.Flags&llkhfInjected == 0 {
			// Injected Esc (SendInput by apps/agent) never counts.
			switch wParam {
			case wmKeyUp, wmSysKeyUp:
				escDown = false
			case wmKeyDown, wmSysKeyDown:
				if !escDown { // ignore auto-repeat while held
					escDown = true
					if m.esc.Press(time.Now()) {
						m.fire(m.cb.OnStop)
					}
				}
			}
		}
	}
	var hook uintptr
	if m != nil {
		m.mu.Lock()
		hook = m.hook
		m.mu.Unlock()
	}
	r, _, _ := procCallNextHookEx.Call(hook, uintptr(int64(nCode)), wParam, lParam)
	return r
}

func overlayFontFace(text string) string {
	for _, r := range text {
		if r >= 0x0980 && r <= 0x09FF {
			return "Nirmala UI"
		}
	}
	return "Segoe UI"
}

// Overlay validates and draws cmd on the click-through overlay. Coordinates
// are absolute screen coordinates (primary-monitor origin; monitors left of
// or above the primary are clamped in this version). The drawing auto-clears
// after cmd.DurationMS.
func (m *Manager) Overlay(cmd OverlayCmd) error {
	m.mu.Lock()
	closed, started, vw, vh, overlay := m.closed, m.started, m.virtW, m.virtH, m.overlayHwnd
	m.mu.Unlock()
	if closed {
		return ErrClosed
	}
	if !started {
		return ErrNotStarted
	}
	validated, err := cmd.Validate(vw, vh)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.last, m.hasLast = validated, true
	m.mu.Unlock()
	procPostMessageW.Call(overlay, wmOverlayRefresh, 0, 0)
	return nil
}

func (m *Manager) ClearOverlay() error { return m.Overlay(OverlayCmd{Kind: OverlayClear}) }

// LastOverlay returns the most recent validated overlay command, if any.
// The returned Items slice is a copy; mutating it cannot corrupt the
// recorded command or a paint in progress.
func (m *Manager) LastOverlay() (OverlayCmd, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.last.clone(), m.hasLast
}

func (m *Manager) paintOverlay(hwnd uintptr) {
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	defer procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))

	m.mu.Lock()
	cmd, has, ox, oy, vw, vh := m.last, m.hasLast, m.originX, m.originY, m.virtW, m.virtH
	m.mu.Unlock()

	// Transparent background via colour key.
	keyBrush, _, _ := procCreateSolidBrush.Call(colorKeyMagenta)
	full := rect{0, 0, int32(vw), int32(vh)}
	procFillRect.Call(hdc, uintptr(unsafe.Pointer(&full)), keyBrush)
	procDeleteObject.Call(keyBrush)
	if !has || cmd.Kind == OverlayClear {
		return
	}
	x, y := cmd.X-ox, cmd.Y-oy

	switch cmd.Kind {
	case OverlayCircle:
		pen, _, _ := procCreatePen.Call(0, 4, colorAccent)
		oldPen, _, _ := procSelectObject.Call(hdc, pen)
		nullB, _, _ := procGetStockObject.Call(nullBrush)
		oldBrush, _, _ := procSelectObject.Call(hdc, nullB)
		r := cmd.Radius
		procEllipse.Call(hdc, uintptr(int64(x-r)), uintptr(int64(y-r)),
			uintptr(int64(x+r)), uintptr(int64(y+r)))
		// Centre dot.
		dot, _, _ := procCreateSolidBrush.Call(colorCyan)
		procSelectObject.Call(hdc, dot)
		procEllipse.Call(hdc, uintptr(int64(x-4)), uintptr(int64(y-4)),
			uintptr(int64(x+4)), uintptr(int64(y+4)))
		procSelectObject.Call(hdc, oldBrush)
		procSelectObject.Call(hdc, oldPen)
		procDeleteObject.Call(dot)
		procDeleteObject.Call(pen)
		// Step label pill under the circle (was carried in Text
		// but never painted).
		if cmd.Text != "" {
			lw := clamp(28+len([]rune(cmd.Text))*8, 90, 440)
			lh := 36
			lx := clamp(x-lw/2, 8, max(8, vw-lw-8))
			ly := clamp(y+r+10, 8, max(8, vh-lh-8))
			lbrush, _, _ := procCreateSolidBrush.Call(colorNoteBG)
			lpen, _, _ := procCreatePen.Call(0, 2, colorPointer)
			loldBrush, _, _ := procSelectObject.Call(hdc, lbrush)
			loldPen, _, _ := procSelectObject.Call(hdc, lpen)
			procRoundRect.Call(hdc, uintptr(int64(lx)), uintptr(int64(ly)),
				uintptr(int64(lx+lw)), uintptr(int64(ly+lh)), 12, 12)
			face, _ := syscall.UTF16PtrFromString(overlayFontFace(cmd.Text))
			font, _, _ := procCreateFontW.Call(^uintptr(15), 0, 0, 0, 600, 0, 0, 0,
				0, 0, 0, 0, 0, uintptr(unsafe.Pointer(face)))
			loldFont, _, _ := procSelectObject.Call(hdc, font)
			procSetTextColor.Call(hdc, colorWhite)
			procSetBkMode.Call(hdc, transparentBk)
			text, _ := syscall.UTF16PtrFromString(cmd.Text)
			tr := rect{int32(lx + 12), int32(ly), int32(lx + lw - 10), int32(ly + lh)}
			procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(text)), ^uintptr(0),
				uintptr(unsafe.Pointer(&tr)),
				dtLeft|dtVCenter|dtSingleLine|dtNoPrefix|dtEndEllipsis)
			procSelectObject.Call(hdc, loldFont)
			procSelectObject.Call(hdc, loldBrush)
			procSelectObject.Call(hdc, loldPen)
			procDeleteObject.Call(font)
			procDeleteObject.Call(lbrush)
			procDeleteObject.Call(lpen)
		}
	case OverlayArrow:
		x2, y2 := cmd.X2-ox, cmd.Y2-oy
		pen, _, _ := procCreatePen.Call(0, 4, colorCyan)
		oldPen, _, _ := procSelectObject.Call(hdc, pen)
		procMoveToEx.Call(hdc, uintptr(int64(x2)), uintptr(int64(y2)), 0)
		procLineTo.Call(hdc, uintptr(int64(x)), uintptr(int64(y)))
		angle := math.Atan2(float64(y-y2), float64(x-x2))
		for _, spread := range []float64{2.65, -2.65} { // ~152 degrees back
			hx := x + int(26*math.Cos(angle+spread))
			hy := y + int(26*math.Sin(angle+spread))
			procMoveToEx.Call(hdc, uintptr(int64(x)), uintptr(int64(y)), 0)
			procLineTo.Call(hdc, uintptr(int64(hx)), uintptr(int64(hy)))
		}
		procSelectObject.Call(hdc, oldPen)
		procDeleteObject.Call(pen)
	case OverlayPointer:
		// Agent's own triangular pointer, tip at (x, y): blue #2563EB
		// fill with a white outline, so it reads as "Orbital is pointing
		// here" and never blends into the app underneath.
		pts := []point{
			{int32(x), int32(y)},
			{int32(x + 26), int32(y + 30)},
			{int32(x + 11), int32(y + 30)},
			{int32(x + 16), int32(y + 44)},
			{int32(x + 8), int32(y + 47)},
			{int32(x + 3), int32(y + 34)},
		}
		brush, _, _ := procCreateSolidBrush.Call(colorPointer)
		pen, _, _ := procCreatePen.Call(0, 2, colorWhite)
		oldBrush, _, _ := procSelectObject.Call(hdc, brush)
		oldPen, _, _ := procSelectObject.Call(hdc, pen)
		procPolygon.Call(hdc, uintptr(unsafe.Pointer(&pts[0])), uintptr(len(pts)))
		procSelectObject.Call(hdc, oldBrush)
		procSelectObject.Call(hdc, oldPen)
		procDeleteObject.Call(brush)
		procDeleteObject.Call(pen)
	case OverlayNumbers:
		// Number badges (set-of-marks): blue #2563EB rounded badge with
		// white outline + white number, centred on each item anchor
		// (the element's top-left corner), clamped fully on-screen.
		// An item Label, when present, is drawn as a dark pill beside
		// its badge; empty labels keep the marks clean.
		brush, _, _ := procCreateSolidBrush.Call(colorPointer)
		pen, _, _ := procCreatePen.Call(0, 2, colorWhite)
		labelBrush, _, _ := procCreateSolidBrush.Call(colorNoteBG)
		labelPen, _, _ := procCreatePen.Call(0, 1, colorPointer)
		labelTextAll := ""
		for _, it := range cmd.Items {
			labelTextAll += it.Label
		}
		face, _ := syscall.UTF16PtrFromString(overlayFontFace(labelTextAll))
		font, _, _ := procCreateFontW.Call(^uintptr(14), 0, 0, 0, 600, 0, 0, 0,
			0, 0, 0, 0, 0, uintptr(unsafe.Pointer(face))) // height -15
		oldBrush, _, _ := procSelectObject.Call(hdc, brush)
		oldPen, _, _ := procSelectObject.Call(hdc, pen)
		oldFont, _, _ := procSelectObject.Call(hdc, font)
		procSetTextColor.Call(hdc, colorWhite)
		procSetBkMode.Call(hdc, transparentBk)
		for _, item := range cmd.Items {
			ix, iy := item.X-ox, item.Y-oy
			num := fmt.Sprintf("%d", item.Num)
			bw := 24
			if len(num) == 2 {
				bw = 32
			} else if len(num) >= 3 {
				bw = 40
			}
			const bh = 24
			bx := clamp(ix-bw/2, 2, max(2, vw-bw-2))
			by := clamp(iy-bh/2, 2, max(2, vh-bh-2))
			procRoundRect.Call(hdc, uintptr(int64(bx)), uintptr(int64(by)),
				uintptr(int64(bx+bw)), uintptr(int64(by+bh)), 10, 10)
			numText, _ := syscall.UTF16PtrFromString(num)
			tr := rect{int32(bx), int32(by), int32(bx + bw), int32(by + bh)}
			procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(numText)), ^uintptr(0),
				uintptr(unsafe.Pointer(&tr)),
				dtCenter|dtVCenter|dtSingleLine|dtNoPrefix)
			if item.Label == "" {
				continue
			}
			lw := clamp(16+len([]rune(item.Label))*7, 40, 240)
			lx := bx + bw + 6
			if lx+lw > vw-2 {
				lx = bx - lw - 6 // flip to the badge's left near the edge
			}
			lx = clamp(lx, 2, max(2, vw-lw-2))
			procSelectObject.Call(hdc, labelBrush)
			procSelectObject.Call(hdc, labelPen)
			procRoundRect.Call(hdc, uintptr(int64(lx)), uintptr(int64(by)),
				uintptr(int64(lx+lw)), uintptr(int64(by+bh)), 10, 10)
			procSelectObject.Call(hdc, brush)
			procSelectObject.Call(hdc, pen)
			labelText, _ := syscall.UTF16PtrFromString(item.Label)
			ltr := rect{int32(lx + 8), int32(by), int32(lx + lw - 6), int32(by + bh)}
			procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(labelText)), ^uintptr(0),
				uintptr(unsafe.Pointer(&ltr)),
				dtLeft|dtVCenter|dtSingleLine|dtNoPrefix|dtEndEllipsis)
		}
		procSelectObject.Call(hdc, oldFont)
		procSelectObject.Call(hdc, oldBrush)
		procSelectObject.Call(hdc, oldPen)
		procDeleteObject.Call(font)
		procDeleteObject.Call(labelPen)
		procDeleteObject.Call(labelBrush)
		procDeleteObject.Call(pen)
		procDeleteObject.Call(brush)
	case OverlayLabel:
		// Compact one-line label pill near (x, y): dark background,
		// blue outline, white text. Smaller than a note — it names
		// the thing being pointed at without covering the app.
		w := clamp(28+len([]rune(cmd.Text))*8, 90, 440)
		h := 36
		nx := clamp(x+18, 8, max(8, vw-w-8))
		ny := clamp(y+18, 8, max(8, vh-h-8))
		brush, _, _ := procCreateSolidBrush.Call(colorNoteBG)
		pen, _, _ := procCreatePen.Call(0, 2, colorPointer)
		oldBrush, _, _ := procSelectObject.Call(hdc, brush)
		oldPen, _, _ := procSelectObject.Call(hdc, pen)
		procRoundRect.Call(hdc, uintptr(int64(nx)), uintptr(int64(ny)),
			uintptr(int64(nx+w)), uintptr(int64(ny+h)), 12, 12)
		face, _ := syscall.UTF16PtrFromString(overlayFontFace(cmd.Text))
		font, _, _ := procCreateFontW.Call(^uintptr(15), 0, 0, 0, 600, 0, 0, 0,
			0, 0, 0, 0, 0, uintptr(unsafe.Pointer(face))) // height -16
		oldFont, _, _ := procSelectObject.Call(hdc, font)
		procSetTextColor.Call(hdc, colorWhite)
		procSetBkMode.Call(hdc, transparentBk)
		text, _ := syscall.UTF16PtrFromString(cmd.Text)
		tr := rect{int32(nx + 12), int32(ny), int32(nx + w - 10), int32(ny + h)}
		procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(text)), ^uintptr(0),
			uintptr(unsafe.Pointer(&tr)),
			dtLeft|dtVCenter|dtSingleLine|dtNoPrefix|dtEndEllipsis)
		procSelectObject.Call(hdc, oldFont)
		procSelectObject.Call(hdc, oldBrush)
		procSelectObject.Call(hdc, oldPen)
		procDeleteObject.Call(font)
		procDeleteObject.Call(brush)
		procDeleteObject.Call(pen)
	case OverlayNote:
		w := 32 + len([]rune(cmd.Text))*9
		if w > 440 {
			w = 440
		}
		if w < 160 {
			w = 160
		}
		// Height from estimated wrapped lines (was fixed 64px,
		// silently clipping multi-step notes).
		cpl := max(10, (w-28)/9)
		lines := 1
		for _, part := range strings.Split(cmd.Text, "\n") {
			lines += len([]rune(part)) / cpl
		}
		h := clamp(30+lines*22, 64, max(64, vh-16))
		nx := clamp(x+24, 8, max(8, vw-w-8))
		ny := clamp(y+24, 8, max(8, vh-h-8))
		brush, _, _ := procCreateSolidBrush.Call(colorNoteBG)
		pen, _, _ := procCreatePen.Call(0, 2, colorAccent)
		oldBrush, _, _ := procSelectObject.Call(hdc, brush)
		oldPen, _, _ := procSelectObject.Call(hdc, pen)
		procRoundRect.Call(hdc, uintptr(int64(nx)), uintptr(int64(ny)),
			uintptr(int64(nx+w)), uintptr(int64(ny+h)), 16, 16)
		face, _ := syscall.UTF16PtrFromString(overlayFontFace(cmd.Text))
		font, _, _ := procCreateFontW.Call(^uintptr(17), 0, 0, 0, 600, 0, 0, 0,
			0, 0, 0, 0, 0, uintptr(unsafe.Pointer(face))) // height -18
		oldFont, _, _ := procSelectObject.Call(hdc, font)
		procSetTextColor.Call(hdc, colorWhite)
		procSetBkMode.Call(hdc, transparentBk)
		text, _ := syscall.UTF16PtrFromString(cmd.Text)
		tr := rect{int32(nx + 14), int32(ny + 10), int32(nx + w - 14), int32(ny + h - 8)}
		procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(text)), ^uintptr(0),
			uintptr(unsafe.Pointer(&tr)), dtLeft|dtWordBreak|dtNoPrefix)
		procSelectObject.Call(hdc, oldFont)
		procSelectObject.Call(hdc, oldBrush)
		procSelectObject.Call(hdc, oldPen)
		procDeleteObject.Call(font)
		procDeleteObject.Call(brush)
		procDeleteObject.Call(pen)
	}
}

// --- Pill window -----------------------------------------------------------
//
// the window is identified by PID+visible+browser-class+title (never
// title alone), maximize is stripped, size is DPI-scaled and clamped to a
// min/max band, and a restyle enforcement loop keeps it that way — Edge
// restoring a tiny/maximized placement from its profile, or re-asserting
// its frame after our first SetWindowPos, is corrected within ~700ms
// instead of persisting as the photo-1 strip / photo-2 white fullscreen.
// If frameless styling cannot be verified, FallbackNormalWindow keeps a
// normal-sized usable window (caption kept, maximize removed, full UI).

// SetBrowserPID records the launched Edge/Chrome process so only its
// window is ever restyled.
func (m *Manager) SetBrowserPID(pid uint32) {
	m.mu.Lock()
	m.browserPID = pid
	m.mu.Unlock()
}

var (
	enumMu     sync.Mutex
	enumSearch struct {
		exclude map[uintptr]bool
		cands   []WindowCandidate
	}
)

func enumWindowsProc(hwnd, _ uintptr) uintptr {
	if enumSearch.exclude[hwnd] {
		return 1
	}
	vis, _, _ := procIsWindowVisible.Call(hwnd)
	var pid uint32
	procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	classBuf := make([]uint16, 128)
	procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&classBuf[0])), uintptr(len(classBuf)))
	class := syscall.UTF16ToString(classBuf)
	if !IsBrowserWindowClass(class) {
		return 1 // cheap filter first; title/PID checked in Select
	}
	length, _, _ := procGetWindowTextLengthW.Call(hwnd)
	title := ""
	if length > 0 {
		buf := make([]uint16, length+1)
		procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		title = syscall.UTF16ToString(buf)
	}
	enumSearch.cands = append(enumSearch.cands, WindowCandidate{
		Hwnd: hwnd, PID: pid, Visible: vis != 0, Class: class, Title: title,
	})
	return 1 // collect all; selection logic is pure/tested
}

func (m *Manager) findWindow(titleSubstr string) uintptr {
	enumMu.Lock()
	defer enumMu.Unlock()
	m.mu.Lock()
	exclude := map[uintptr]bool{m.hostHwnd: true, m.overlayHwnd: true}
	pid := m.browserPID
	m.mu.Unlock()
	enumSearch.exclude = exclude
	enumSearch.cands = nil
	procEnumWindows.Call(enumWindowsCB, 0)
	return SelectWindowCandidate(enumSearch.cands, titleSubstr, pid)
}

func windowDPI(hwnd uintptr) int {
	if hwnd != 0 {
		if r, _, _ := procGetDpiForWindow.Call(hwnd); r != 0 {
			return NormalizeDPI(int(r))
		}
	}
	return 96
}

func windowStyle(hwnd uintptr) uint32 {
	r, _, _ := procGetWindowLongPtrW.Call(hwnd, longIndex(gwlStyle))
	return uint32(r)
}

// includeInCapture applies WDA_NONE so the window ALWAYS shows in
// screenshots and screen share (user choice), clearing any exclusion a
// previous version set on a reused HWND. Returns verified success.
func includeInCapture(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	r, _, _ := procSetWindowDisplayAffinity.Call(hwnd, wdaNone)
	return r != 0
}

// AffinityOK reports whether capture-visibility (WDA_NONE) was verified
// on the pill and overlay windows: true = shows in screenshot/share.
func (m *Manager) AffinityOK() (pill, overlay bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pillAffinity, m.overlayAffinity
}

// OwnRects returns the pill window's screen rect for capture masking.
func (m *Manager) OwnRects() []image.Rectangle {
	var out []image.Rectangle
	if r, ok := m.pillRect(); ok {
		out = append(out, image.Rect(int(r.Left), int(r.Top), int(r.Right), int(r.Bottom)))
	}
	// Overlay is capture-visible now; masking its full-screen rect would
	// blank own vision frames, so only mask it if WDA_NONE failed to apply
	// AND something is drawn (legacy safety, coverage guard -> placeholder).
	m.mu.Lock()
	aff, has, oh := m.overlayAffinity, m.hasLast, m.overlayHwnd
	m.mu.Unlock()
	if !aff && has && oh != 0 {
		var r rect
		if ok, _, _ := procGetWindowRect.Call(oh, uintptr(unsafe.Pointer(&r))); ok != 0 {
			out = append(out, image.Rect(int(r.Left), int(r.Top), int(r.Right), int(r.Bottom)))
		}
	}
	return out
}

func (m *Manager) pillRect() (rect, bool) {
	m.mu.Lock()
	hwnd := m.pillHwnd
	m.mu.Unlock()
	if hwnd == 0 {
		return rect{}, false
	}
	var r rect
	if ok, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r))); ok == 0 {
		return rect{}, false
	}
	return r, true
}

// placeWindow sizes/positions hwnd for state at its real DPI, top-center
// (or preserving centre/top when keepCentre), with SWP_FRAMECHANGED so the
// frame change actually takes effect, then verifies the resulting rect is
// inside the anti-strip/anti-maximize band.
// roundWindowCorners (v4.1 photo fix): DWM rounded corners + rounded
// clip region so no dark square corners show around the pill/panel.
func roundWindowCorners(hwnd uintptr, w, h, dpi int, state PillState) {
	var pref uint32 = 2 // DWMWCP_ROUND
	procDwmSetWindowAttribute.Call(hwnd, 33, uintptr(unsafe.Pointer(&pref)), 4)
	if state == PillOrb {
		// Clean round orb only: elliptic clip, no square piece around it.
		if rgn, _, _ := procCreateEllipticRgn.Call(0, 0, uintptr(w+1), uintptr(h+1)); rgn != 0 {
			if ok, _, _ := procSetWindowRgn.Call(hwnd, rgn, 1); ok == 0 {
				procDeleteObject.Call(rgn) // ownership transfers only on success
			}
		}
		return
	}
	r := ScaleLogical(28, dpi)
	if rgn, _, _ := procCreateRoundRectRgn.Call(0, 0, uintptr(w+1), uintptr(h+1), uintptr(2*r), uintptr(2*r)); rgn != 0 { // ellipse DIAMETER
		if ok, _, _ := procSetWindowRgn.Call(hwnd, rgn, 1); ok == 0 {
			procDeleteObject.Call(rgn)
		}
	}
}

// applyWindowMode flips the ex-style + z-order band for state
// : big = normal window (APPWINDOW, not topmost, taskbar
// button); orb/pill/ask/expanded = topmost tool-window. The
// captioned fallback keeps whatever style it already has.
func (m *Manager) applyWindowMode(hwnd uintptr, state PillState) {
	m.mu.Lock()
	fallback := m.fallback
	m.mu.Unlock()
	if hwnd == 0 || fallback {
		return
	}
	if st := windowStyle(hwnd); !StyleMatchesState(state, st) {
		procSetWindowLongPtrW.Call(hwnd, longIndex(gwlStyle),
			uintptr(WindowStyleFor(state, st)))
	}
	ex, _, _ := procGetWindowLongPtrW.Call(hwnd, longIndex(gwlExStyle))
	want := WindowExStyle(state, uint32(ex))
	if uint32(ex) != want {
		procSetWindowLongPtrW.Call(hwnd, longIndex(gwlExStyle), uintptr(want))
	}
	// Z-order band change needs its own SetWindowPos (ex-style alone
	// does not move a window out of the topmost band).
	procSetWindowPos.Call(hwnd, zOrderForState(state), 0, 0, 0, 0,
		swpNoMove|swpNoSize|swpNoActivate|swpFrameChanged)
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func (m *Manager) placeWindow(hwnd uintptr, state PillState, keepCentre bool) bool {
	m.mu.Lock()
	maximized := m.maximized
	m.mu.Unlock()
	if maximized && state == PillBig {
		m.applyWindowMode(hwnd, state)
		return true // manual maximize owns the rect; never re-place
	}
	m.applyWindowMode(hwnd, state)
	dpi := windowDPI(hwnd)
	sw, sh := metric(smCXScreen), metric(smCYScreen)
	w, h := PhysicalSize(state, dpi, sw, sh)
	if state == PillBig && keepCentre {
		// User drag-resized: keep their size (min-band clamp only),
		// never snap back to the default 1100x720.
		if r, ok := m.pillRect(); ok && int(r.Right-r.Left) > 0 {
			w, h = ClampPhysicalSize(state, dpi, sw, sh,
				int(r.Right-r.Left), int(r.Bottom-r.Top))
		}
	}
	// orb/pill/Ask dock top-right corner; panel centres.
	// big window centres both axes, always (keepCentre ignored).
	x, y := DockPosition(state, sw, w)
	if state == PillBig && keepCentre {
		// Already big (enforce/drag): keep the user's position,
		// never snap back to centre — including on a second monitor
		// (virtual-screen clamp, origin may be negative).
		if r, ok := m.pillRect(); ok && int(r.Right-r.Left) > 0 {
			x, y = ClampToVirtual(metric(smXVirtual), metric(smYVirtual),
				metric(smCXVirtual), metric(smCYVirtual), w, h,
				int(r.Left), int(r.Top))
		} else {
			x, y = CenterPosition(sw, sh, w, h)
		}
	} else if state == PillBig {
		x, y = CenterPosition(sw, sh, w, h) // entering big: centred once
	} else if state != PillExpanded {
		x = clamp(sw-w-ScaleLogical(SnapMargin, dpi), 0, max(0, sw-w))
		y = ScaleLogical(SnapTop, dpi)
	} else {
		y = ScaleLogical(SnapTop, dpi)
	}
	if keepCentre && state != PillBig {
		// Preserve the RIGHT edge + top: shrinking to the tiny orb
		// stays in its corner, expanding grows leftwards on-screen,
		// and a user-dragged position is respected either way.
		if r, ok := m.pillRect(); ok && int(r.Right-r.Left) > 0 {
			x, y = ClampToVirtual(metric(smXVirtual), metric(smYVirtual),
				metric(smCXVirtual), metric(smCYVirtual), w, h,
				int(r.Right)-w, int(r.Top))
		}
	}
	// eased window morph: interpolate the native rect in
	// ~160ms (10 steps) instead of a jump. Aborts if state moved on;
	// final exact placement + band verify below still owns truth.
	if r0, ok := m.pillRect(); ok {
		sx, sy := int(r0.Left), int(r0.Top)
		sw0, sh0 := int(r0.Right-r0.Left), int(r0.Bottom-r0.Top)
		if sw0 > 0 && (absInt(x-sx)+absInt(y-sy)+absInt(w-sw0)+absInt(h-sh0) > 24) {
			m.animating.Store(true)
			defer m.animating.Store(false)
			for i := 1; i < 10; i++ {
				if m.pill.State() != state {
					break
				}
				t := float64(i) / 10
				procSetWindowPos.Call(hwnd, zOrderForState(state),
					uintptr(int64(LerpInt(sx, x, t))), uintptr(int64(LerpInt(sy, y, t))),
					uintptr(int64(LerpInt(sw0, w, t))), uintptr(int64(LerpInt(sh0, h, t))),
					swpNoActivate|swpFrameChanged|swpShowWindow)
				time.Sleep(16 * time.Millisecond)
			}
		}
	}
	for attempt := 0; attempt < 2; attempt++ {
		procSetWindowPos.Call(hwnd, zOrderForState(state), uintptr(int64(x)), uintptr(int64(y)),
			uintptr(int64(w)), uintptr(int64(h)),
			swpNoActivate|swpFrameChanged|swpShowWindow)
		var r rect
		if ok, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r))); ok != 0 {
			rw, rh := int(r.Right-r.Left), int(r.Bottom-r.Top)
			if SizeInBand(state, dpi, sw, sh, rw, rh) {
				roundWindowCorners(hwnd, rw, rh, dpi, state)
				return true
			}
		}
		time.Sleep(120 * time.Millisecond) // Edge may settle async; retry once
	}
	return false
}

// StylePillWindow finds the launched browser's app window, strips its
// frame + maximize box, makes it always-on-top + tool-window, excludes it
// from capture (best-effort), sizes it DPI-scaled for the current state
// (expanded 460x640 logical at startup) and docks it top-center. Style and
// size are VERIFIED by re-reading them; unverified styling is an error so
// the caller can retry, then fall back to a normal window — never a strip.
func (m *Manager) StylePillWindow(titleSubstr string) error {
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return ErrClosed
	}
	hwnd := m.findWindow(titleSubstr)
	if hwnd == 0 {
		return ErrPillWindowNotFound
	}
	if zoomed, _, _ := procIsZoomed.Call(hwnd); zoomed != 0 {
		procShowWindow.Call(hwnd, swRestore) // un-maximize first (photo 2)
	}
	procSetWindowLongPtrW.Call(hwnd, longIndex(gwlStyle),
		uintptr(FramelessStyle(windowStyle(hwnd))))
	exStyle, _, _ := procGetWindowLongPtrW.Call(hwnd, longIndex(gwlExStyle))
	procSetWindowLongPtrW.Call(hwnd, longIndex(gwlExStyle),
		uintptr(WindowExStyle(m.pill.State(), uint32(exStyle))))
	if !StyleIsFrameless(windowStyle(hwnd)) {
		return errors.New("ui: frameless style not verified")
	}
	affinity := includeInCapture(hwnd)
	m.mu.Lock()
	m.pillHwnd = hwnd
	m.pillAffinity = affinity
	m.fallback = false
	m.hidden = false
	m.mu.Unlock()
	if !m.placeWindow(hwnd, m.pill.State(), false) {
		return errors.New("ui: pill size not verified in band")
	}
	m.startRestyleLoop()
	return nil
}

// FallbackNormalWindow is the restyle-failure path: a normal-sized window
// with its caption/close intact and the full expanded UI inside, maximize
// removed and size clamped by the same enforcement loop. Usable beats
// pretty; it is never a tiny strip and never fullscreen-white.
func (m *Manager) FallbackNormalWindow(titleSubstr string) error {
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return ErrClosed
	}
	hwnd := m.findWindow(titleSubstr)
	if hwnd == 0 {
		// Last resort: any visible browser window with the title, even if
		// the PID did not match (browser handed off to another process).
		m.mu.Lock()
		saved := m.browserPID
		m.browserPID = 0
		m.mu.Unlock()
		hwnd = m.findWindow(titleSubstr)
		m.mu.Lock()
		m.browserPID = saved
		m.mu.Unlock()
		if hwnd == 0 {
			return ErrPillWindowNotFound
		}
	}
	if zoomed, _, _ := procIsZoomed.Call(hwnd); zoomed != 0 {
		procShowWindow.Call(hwnd, swRestore)
	}
	procSetWindowLongPtrW.Call(hwnd, longIndex(gwlStyle),
		uintptr(FallbackStyle(windowStyle(hwnd))))
	if windowStyle(hwnd)&StyleMaximizeBox != 0 {
		return errors.New("ui: fallback maximize removal not verified")
	}
	_ = m.pill.Transition(PillExpanded)
	m.mu.Lock()
	m.pillHwnd = hwnd
	m.fallback = true
	m.hidden = false
	m.mu.Unlock()
	if !m.placeWindow(hwnd, PillExpanded, false) {
		return errors.New("ui: fallback size not verified in band")
	}
	m.startRestyleLoop()
	return nil
}

// startRestyleLoop enforces frame/size/maximize invariants ~1.4x/sec.
// It only intervenes when something drifted (zoomed, frame back, size out
// of band, window recreated), so dragging and state resizes are untouched.
func (m *Manager) startRestyleLoop() {
	m.mu.Lock()
	if m.restyleRunning || m.closed {
		m.mu.Unlock()
		return
	}
	m.restyleRunning = true
	m.restyleStop = make(chan struct{})
	stop := m.restyleStop
	m.mu.Unlock()
	go func() {
		ticker := time.NewTicker(700 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				m.enforceWindow()
			}
		}
	}()
}

func (m *Manager) enforceWindow() {
	m.mu.Lock()
	hwnd, closed, hidden, fallback := m.pillHwnd, m.closed, m.hidden, m.fallback
	m.mu.Unlock()
	if closed || hidden || hwnd == 0 || m.animating.Load() {
		return // eased morph intermediates are out-of-band on purpose
	}
	if alive, _, _ := procIsWindow.Call(hwnd); alive == 0 {
		m.mu.Lock()
		native := m.native
		m.mu.Unlock()
		if native {
			return
		} // own window closed; never hunt for Edge
		// Edge recreated its window: re-find by PID/class/title, restyle.
		if fallback {
			_ = m.FallbackNormalWindow("Orbital")
		} else {
			_ = m.StylePillWindow("Orbital")
		}
		return
	}
	if iconic, _, _ := procIsIconic.Call(hwnd); iconic != 0 {
		// Sync the flag: taskbar/Win+Down minimize bypasses
		// MinimizeWindow, and TogglePill must still restore
		// instead of toggling state on an invisible window.
		m.mu.Lock()
		m.minimized = true
		m.mu.Unlock()
		return // user minimized it; tray/hotkey brings it back
	}
	m.mu.Lock()
	if m.minimized {
		m.minimized = false // restored via taskbar: flag was stale
	}
	m.mu.Unlock()
	state := m.pill.State()
	m.mu.Lock()
	maximized, fallbackMode := m.maximized, m.fallback
	m.mu.Unlock()
	if maximized && state == PillBig {
		// Manual maximize owns the rect: no zoom-restore, no band
		// clamp, no re-place. Only ex-style drift is corrected.
		if !fallbackMode {
			ex, _, _ := procGetWindowLongPtrW.Call(hwnd, longIndex(gwlExStyle))
			if !ExStyleMatchesState(state, uint32(ex)) {
				m.applyWindowMode(hwnd, state)
			}
		}
		return
	}
	drifted := false
	if !fallbackMode {
		ex, _, _ := procGetWindowLongPtrW.Call(hwnd, longIndex(gwlExStyle))
		if !ExStyleMatchesState(state, uint32(ex)) {
			m.applyWindowMode(hwnd, state) // topmost/tool/app drift
			drifted = true
		}
	}
	if zoomed, _, _ := procIsZoomed.Call(hwnd); zoomed != 0 {
		procShowWindow.Call(hwnd, swRestore)
		drifted = true
	}
	style := windowStyle(hwnd)
	if fallback {
		if style&StyleMaximizeBox != 0 {
			procSetWindowLongPtrW.Call(hwnd, longIndex(gwlStyle),
				uintptr(FallbackStyle(style)))
			drifted = true
		}
	} else if !StyleMatchesState(state, style) {
		procSetWindowLongPtrW.Call(hwnd, longIndex(gwlStyle),
			uintptr(WindowStyleFor(state, style)))
		drifted = true
	}
	if r, ok := m.pillRect(); ok {
		rw, rh := int(r.Right-r.Left), int(r.Bottom-r.Top)
		if !SizeInBand(state, windowDPI(hwnd), metric(smCXScreen), metric(smCYScreen), rw, rh) {
			drifted = true
		}
	} else {
		drifted = true
	}
	if drifted {
		m.placeWindow(hwnd, state, true)
		affinity := includeInCapture(hwnd)
		m.mu.Lock()
		m.pillAffinity = affinity
		m.mu.Unlock()
	}
}

// MovePill moves the pill by (dx, dy) physical px — wire to drag deltas
// from the web UI (JS multiplies by devicePixelRatio). On drag end it
// snaps to the nearest top dock zone.
func (m *Manager) MovePill(dx, dy int, end bool) (x, y int, zone SnapZone, err error) {
	r, ok := m.pillRect()
	if !ok {
		return 0, 0, SnapNone, ErrPillWindowNotFound
	}
	state := m.pill.State()
	m.mu.Lock()
	hwnd, maximized := m.pillHwnd, m.maximized
	m.mu.Unlock()
	if maximized && state == PillBig {
		return int(r.Left), int(r.Top), SnapNone, nil // maximized: no drag
	}
	nx, ny := int(r.Left)+dx, int(r.Top)+dy
	// Virtual-screen clamp: dragging to a second monitor (negative
	// origin included) must not be clamped back to the primary.
	nx, ny = ClampToVirtual(metric(smXVirtual), metric(smYVirtual),
		metric(smCXVirtual), metric(smCYVirtual),
		int(r.Right-r.Left), int(r.Bottom-r.Top), nx, ny)
	zone = SnapNone
	if end && !IsNormalWindowState(state) &&
		nx+int(r.Right-r.Left)/2 >= 0 && nx < metric(smCXScreen) {
		// Snap zones are primary-screen docks; a floating window
		// dropped on another monitor stays where the user put it.
		// Floating states snap to a top dock; the big normal window
		// stays exactly where the user dragged it.
		nx, ny, zone = SnapPosition(metric(smCXScreen), metric(smCYScreen),
			int(r.Right-r.Left), int(r.Bottom-r.Top), nx, ny)
	}
	procSetWindowPos.Call(hwnd, zOrderForState(state), uintptr(int64(nx)), uintptr(int64(ny)),
		0, 0, swpNoSize|swpNoActivate)
	return nx, ny, zone, nil
}

func (m *Manager) applyPillSize(state PillState) {
	m.applyPillSizeFrom(state, state)
}

// applyPillSizeFrom: entering big centres once; already-big keeps
// the user's dragged position. Leaving big clears manual maximize.
func (m *Manager) applyPillSizeFrom(prev, state PillState) {
	m.mu.Lock()
	hwnd := m.pillHwnd
	if state != PillBig {
		m.maximized, m.hasSavedRect = false, false
	}
	m.mu.Unlock()
	if hwnd == 0 {
		return
	}
	if iconic, _, _ := procIsIconic.Call(hwnd); iconic != 0 {
		// SetWindowPos/SWP_SHOWWINDOW does not un-minimize: without
		// SW_RESTORE a resize while minimized left the window iconic
		// with the flag cleared — tray toggle then changed state on
		// an invisible window instead of restoring it.
		procShowWindow.Call(hwnd, swRestore)
	}
	m.mu.Lock()
	m.minimized = false
	m.mu.Unlock()
	m.applyWindowMode(hwnd, state)
	m.placeWindow(hwnd, state, !(state == PillBig && prev != PillBig))
	affinity := includeInCapture(hwnd)
	m.mu.Lock()
	m.pillAffinity = affinity
	m.mu.Unlock()
}

// ResizePill transitions the pill to state and resizes/re-docks the window
// (keeping its centre and top, DPI-scaled).
func (m *Manager) ResizePill(state PillState) error {
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return ErrClosed
	}
	prev := m.pill.State()
	if err := m.pill.Transition(state); err != nil {
		return err
	}
	m.applyPillSizeFrom(prev, state)
	return nil
}

// TogglePill collapses a surfaced pill to the orb or expands the orb back
// to the pill bar.
func (m *Manager) TogglePill() (PillState, error) {
	m.mu.Lock()
	closed, hidden := m.closed, m.hidden
	m.mu.Unlock()
	if closed {
		return m.pill.State(), ErrClosed
	}
	m.mu.Lock()
	minimized, hwnd := m.minimized, m.pillHwnd
	m.mu.Unlock()
	if hwnd != 0 {
		if iconic, _, _ := procIsIconic.Call(hwnd); iconic != 0 {
			minimized = true // taskbar/Win+Down minimize: flag may lag
		}
	}
	if hidden || minimized { // tray/hotkey restores, never toggles mode
		_ = m.ShowPill()
		return m.pill.State(), nil
	}
	prev := m.pill.State()
	state := m.pill.Toggle()
	m.applyPillSizeFrom(prev, state)
	return state, nil
}

// ShowPill / HidePill show or fully hide the pill window without changing
// its state (TogglePill is the minimize-to-orb path).
func (m *Manager) ShowPill() error {
	m.mu.Lock()
	hwnd, closed := m.pillHwnd, m.closed
	m.mu.Unlock()
	if closed {
		return ErrClosed
	}
	if hwnd == 0 {
		return ErrPillWindowNotFound // flags untouched on failure
	}
	m.mu.Lock()
	m.hidden = false
	m.minimized = false
	m.mu.Unlock()
	if iconic, _, _ := procIsIconic.Call(hwnd); iconic != 0 {
		procShowWindow.Call(hwnd, swRestore)
	}
	procShowWindow.Call(hwnd, swShowNA)
	m.applyWindowMode(hwnd, m.pill.State())
	procBringWindowToTop.Call(hwnd)
	procSetForegroundWindow.Call(hwnd) // second launch / tray: actually focus
	m.enforceWindow()                  // re-clamp immediately, not up to 700ms later
	affinity := includeInCapture(hwnd)
	m.mu.Lock()
	m.pillAffinity = affinity
	m.mu.Unlock()
	return nil
}

func (m *Manager) HidePill() error {
	m.mu.Lock()
	hwnd, closed := m.pillHwnd, m.closed
	m.mu.Unlock()
	if closed {
		return ErrClosed
	}
	if hwnd == 0 {
		return ErrPillWindowNotFound // hidden flag untouched on failure:
		// a stuck hidden=true would stop the enforce loop for good
	}
	m.mu.Lock()
	m.hidden = true
	m.mu.Unlock()
	procShowWindow.Call(hwnd, swHide)
	_ = m.ClearOverlay() // no leftover overlay square either
	return nil
}

func (m *Manager) PillState() PillState { return m.pill.State() }

func (m *Manager) Hidden() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hidden
}

// ResetPosition unsticks the pill: expanded size, top-center, shown,
// restyled (normal-window fallback if frameless styling fails).
func (m *Manager) ResetPosition() error {
	_ = m.pill.Transition(PillExpanded)
	m.mu.Lock()
	m.hidden = false
	m.minimized = false
	m.maximized, m.hasSavedRect = false, false
	native, hwnd := m.native, m.pillHwnd
	m.mu.Unlock()
	if native && hwnd != 0 {
		if m.placeWindow(hwnd, PillExpanded, false) {
			procShowWindow.Call(hwnd, swShowNA)
			return nil
		}
		return ErrPillWindowNotFound
	}
	if err := m.StylePillWindow("Orbital"); err != nil {
		return m.FallbackNormalWindow("Orbital")
	}
	return nil
}

// AdoptNativeWindow (v4): the pill HWND is OUR OWN Win32 window hosting
// WebView2 — created by us at exact size, so no FindWindow/restyle race,
// no Edge profile, no tiny strip. Style it frameless/topmost/tool-window,
// exclude from capture, place expanded top-center, verify size in band.
func (m *Manager) AdoptNativeWindow(hwnd uintptr) error {
	if hwnd == 0 {
		return ErrPillWindowNotFound
	}
	frameless := false
	for attempt := 0; attempt < 3 && !frameless; attempt++ {
		procSetWindowLongPtrW.Call(hwnd, longIndex(gwlStyle), uintptr(FramelessStyle(windowStyle(hwnd))))
		exStyle, _, _ := procGetWindowLongPtrW.Call(hwnd, longIndex(gwlExStyle))
		procSetWindowLongPtrW.Call(hwnd, longIndex(gwlExStyle),
			uintptr(WindowExStyle(m.pill.State(), uint32(exStyle))))
		frameless = StyleIsFrameless(windowStyle(hwnd))
		if !frameless {
			time.Sleep(120 * time.Millisecond)
		}
	}
	affinity := includeInCapture(hwnd)
	m.mu.Lock()
	m.pillHwnd = hwnd
	m.pillAffinity = affinity
	m.native = true
	m.hidden = false
	m.fallback = !frameless
	m.mu.Unlock()
	m.installCloseGate(hwnd)   // Alt+F4 -> Allow/Cancel, never silent quit
	defer m.startRestyleLoop() // enforcement loop ALWAYS runs, even on failure
	if !frameless {
		// Fallback: captioned normal window (close button stays), expanded.
		log.Printf("ui: native frameless adopt failed; captioned fallback")
		procSetWindowLongPtrW.Call(hwnd, longIndex(gwlStyle), uintptr(FallbackStyle(windowStyle(hwnd))))
		_ = m.pill.Transition(PillExpanded)
		if !m.placeWindow(hwnd, PillExpanded, false) {
			return errors.New("ui: native fallback size not verified in band")
		}
		return nil
	}
	if !m.placeWindow(hwnd, m.pill.State(), false) {
		return errors.New("ui: native window size not verified in band")
	}
	return nil
}

// --- v7.23.3 normal big window: minimize / maximize / close gate ---

// MinimizeWindow is a REAL minimize (SW_MINIMIZE): the one HWND —
// big window and orb alike — goes to the taskbar, and the taskbar
// button (APPWINDOW in big) restores it. Not hide-to-pill, not quit.
func (m *Manager) MinimizeWindow() error {
	m.mu.Lock()
	hwnd, closed := m.pillHwnd, m.closed
	m.mu.Unlock()
	if closed {
		return ErrClosed
	}
	if hwnd == 0 {
		return ErrPillWindowNotFound // minimized flag untouched on failure
	}
	m.mu.Lock()
	m.minimized = true
	m.mu.Unlock()
	_ = m.ClearOverlay()
	procShowWindow.Call(hwnd, swMinimize)
	return nil
}

// Maximized reports the manual work-area maximize state (big only).
func (m *Manager) Maximized() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.maximized
}

// CloseRequestSeq counts gated WM_CLOSE requests (Alt+F4 / taskbar
// close). The web UI polls it and shows the Allow/Cancel dialog.
func (m *Manager) CloseRequestSeq() int64 { return m.closeReqSeq.Load() }

func workAreaRectFor(hwnd uintptr) rect {
	// Monitor containing the window (second monitor included).
	if mon, _, _ := procMonitorFromWindow.Call(hwnd, 2); mon != 0 {
		type monitorInfo struct {
			Size    uint32
			Monitor rect
			Work    rect
			Flags   uint32
		}
		mi := monitorInfo{Size: 40}
		if ok, _, _ := procGetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi))); ok != 0 &&
			mi.Work.Right > mi.Work.Left && mi.Work.Bottom > mi.Work.Top {
			return mi.Work
		}
	}
	return workAreaRect()
}

func workAreaRect() rect {
	var r rect
	if ok, _, _ := procSystemParametersInfoW.Call(spiGetWorkArea, 0,
		uintptr(unsafe.Pointer(&r)), 0); ok != 0 &&
		r.Right > r.Left && r.Bottom > r.Top {
		return r
	}
	return rect{0, 0, int32(metric(smCXScreen)), int32(metric(smCYScreen))}
}

// ToggleMaximize manually maximizes the big window to the work area
// (taskbar excluded) or restores the saved rect. Manual, not
// WS_MAXIMIZE: the frameless style/band logic stays untouched, the
// rounded clip region is cleared while maximized, and the enforce
// loop exempts the maximized rect. Big state only.
func (m *Manager) ToggleMaximize() (bool, error) {
	m.mu.Lock()
	hwnd, closed, maximized := m.pillHwnd, m.closed, m.maximized
	m.mu.Unlock()
	if closed {
		return maximized, ErrClosed
	}
	if hwnd == 0 {
		return maximized, ErrPillWindowNotFound
	}
	if m.pill.State() != PillBig {
		return false, nil // floating states never maximize
	}
	m.applyWindowMode(hwnd, PillBig)
	if maximized {
		m.mu.Lock()
		saved, has := m.savedRect, m.hasSavedRect
		m.maximized, m.hasSavedRect = false, false
		m.mu.Unlock()
		if has && saved.Right > saved.Left && saved.Bottom > saved.Top {
			procSetWindowPos.Call(hwnd, hwndNoTopmost,
				uintptr(int64(saved.Left)), uintptr(int64(saved.Top)),
				uintptr(int64(saved.Right-saved.Left)),
				uintptr(int64(saved.Bottom-saved.Top)),
				swpNoActivate|swpFrameChanged|swpShowWindow)
			roundWindowCorners(hwnd, int(saved.Right-saved.Left),
				int(saved.Bottom-saved.Top), windowDPI(hwnd), PillBig)
		} else {
			m.placeWindow(hwnd, PillBig, false)
		}
		return false, nil
	}
	if r, ok := m.pillRect(); ok {
		m.mu.Lock()
		m.savedRect, m.hasSavedRect = r, true
		m.mu.Unlock()
	}
	m.mu.Lock()
	m.maximized = true
	m.minimized = false
	m.mu.Unlock()
	wa := workAreaRectFor(hwnd)
	procSetWindowRgn.Call(hwnd, 0, 1) // square corners while maximized
	var pref uint32                   // DWMWCP_DEFAULT
	procDwmSetWindowAttribute.Call(hwnd, 33, uintptr(unsafe.Pointer(&pref)), 4)
	for attempt := 0; attempt < 2; attempt++ {
		procSetWindowPos.Call(hwnd, hwndNoTopmost,
			uintptr(int64(wa.Left)), uintptr(int64(wa.Top)),
			uintptr(int64(wa.Right-wa.Left)), uintptr(int64(wa.Bottom-wa.Top)),
			swpNoActivate|swpFrameChanged|swpShowWindow)
		if r, ok := m.pillRect(); ok &&
			abs32(r.Left-wa.Left) <= 2 && abs32(r.Top-wa.Top) <= 2 &&
			abs32(r.Right-wa.Right) <= 2 && abs32(r.Bottom-wa.Bottom) <= 2 {
			return true, nil
		}
		time.Sleep(80 * time.Millisecond)
	}
	m.mu.Lock()
	m.maximized = false
	m.mu.Unlock()
	return false, errors.New("ui: maximize not verified")
}

func abs32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

// installCloseGate subclasses OUR OWN native window so Alt+F4 /
// taskbar-close (WM_CLOSE) cannot silently quit: it is swallowed
// and reported; the UI shows Allow/Cancel and only Allow reaches
// /api/quit -> Manager.Close, which opens the gate (allowClose)
// before posting its own WM_CLOSE. Every other message goes to
// WebView2's original wndproc untouched. If subclassing cannot be
// verified, the original proc is restored and Alt+F4 keeps its
// old behaviour (noted, never a broken window).
// Created lazily: a package-level NewCallback(pillWndProc) would be
// an initialization cycle (pillWndProc compares against it).
var pillWndProcCB uintptr
var pillOrigWndProc uintptr // WebView2's proc, survives Manager recreation on the same HWND

func (m *Manager) installCloseGate(hwnd uintptr) {
	if pillWndProcCB == 0 {
		pillWndProcCB = syscall.NewCallback(pillWndProc)
	}
	m.mu.Lock()
	if m.subclassed {
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()
	orig, _, _ := procGetWindowLongPtrW.Call(hwnd, longIndex(gwlWndProc))
	if orig == pillWndProcCB {
		// Already subclassed by a previous Manager on this HWND:
		// adopt the saved original proc. Returning here left
		// origWndProc=0 and pillWndProc fell back to DefWindowProc,
		// breaking WebView2 message handling.
		if pillOrigWndProc != 0 {
			m.mu.Lock()
			m.origWndProc = pillOrigWndProc
			m.subclassed = true
			m.mu.Unlock()
		}
		return
	}
	if orig == 0 {
		return
	}
	procSetWindowLongPtrW.Call(hwnd, longIndex(gwlWndProc), pillWndProcCB)
	got, _, _ := procGetWindowLongPtrW.Call(hwnd, longIndex(gwlWndProc))
	if got != pillWndProcCB {
		procSetWindowLongPtrW.Call(hwnd, longIndex(gwlWndProc), orig)
		log.Printf("ui: close-gate subclass not verified; Alt+F4 ungated")
		return
	}
	pillOrigWndProc = orig
	m.mu.Lock()
	m.origWndProc = orig
	m.subclassed = true
	m.mu.Unlock()
}

func pillWndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	m := getActive()
	if m == nil {
		r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
		return r
	}
	m.mu.Lock()
	orig, pill := m.origWndProc, m.pillHwnd
	m.mu.Unlock()
	if orig == 0 {
		orig = pillOrigWndProc
	}
	if message == 0x0024 && hwnd == pill && m.pill.State() == PillBig {
		// WM_GETMINMAXINFO: let WebView2 fill defaults FIRST.
		// Returning 0 with zero MaxSize/MaxTrack clamped every
		// maximize SetWindowPos back to the old size (fullscreen
		// button did nothing). Then set floor + work-area ceiling.
		var r uintptr
		if orig != 0 && orig != pillWndProcCB {
			r, _, _ = procCallWindowProcW.Call(orig, hwnd, uintptr(message), wParam, lParam)
		} else {
			r, _, _ = procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
		}
		type point struct{ X, Y int32 }
		type minMax struct {
			Reserved, MaxSize, MaxPosition, MinTrack, MaxTrack point
		}
		var mm *minMax
		*(*uintptr)(unsafe.Pointer(&mm)) = lParam
		dpi := windowDPI(hwnd)
		mm.MinTrack.X = int32(ScaleLogical(720, dpi))
		mm.MinTrack.Y = int32(ScaleLogical(480, dpi))
		wa := workAreaRectFor(hwnd)
		mm.MaxSize.X, mm.MaxSize.Y = wa.Right-wa.Left, wa.Bottom-wa.Top
		mm.MaxPosition.X, mm.MaxPosition.Y = wa.Left, wa.Top
		mm.MaxTrack.X, mm.MaxTrack.Y = wa.Right-wa.Left, wa.Bottom-wa.Top
		return r
	}
	if message == wmClose && hwnd == pill && !m.allowClose.Load() {
		m.closeReqSeq.Add(1)
		m.fire(m.cb.OnCloseRequest) // UI: Allow/Cancel confirm
		return 0                    // swallowed: nothing quits yet
	}
	if orig != 0 && orig != pillWndProcCB {
		r, _, _ := procCallWindowProcW.Call(orig, hwnd, uintptr(message), wParam, lParam)
		return r
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return r
}
