package ui

import "strings"

// v3.6 photo-evidence fix: pure layout/window logic, unit-tested off Windows.
//
// Photo 1 (tiny strip, titlebar min/max/cross, clipped white strip) and
// photo 2 (maximized full-white page, pill floating top-center) share root
// causes in v3.5: the pill started as PillBar while Edge opened 460x640, the
// restyle ran ONCE against the first visible window whose title contained
// "Orbital" (no PID/class check, no verification, no enforcement loop), so a
// restored tiny/maximized placement from the dedicated Edge profile — or
// Edge re-asserting its frame after our one SetWindowPos — was never
// corrected. There was also no DPI manifest (only legacy system-DPI
// awareness), so logical sizes were wrong at 125%/150%.
//
// v3.6: start directly in the expanded panel, identify the window by
// PID+visible+browser class+title, strip maximize, clamp size to a
// min/max band in a restyle enforcement loop, and scale by the window's
// real DPI. Everything decision-shaped lives here so Linux tests cover it.

// StartupState is the shape Orbital opens in: the full usable panel, never
// a tiny strip/orb the user has to rescue.
const StartupState = PillBar // v4.1 photo fix: open as pill only, no dark square below

// Logical (CSS px at 96 DPI) window sizes per state.
const (
	ExpandedLogicalW = 340
	ExpandedLogicalH = 440
	PillLogicalW     = 288 // v7.8 much smaller floating bar
	PillLogicalH     = 52
	AskLogicalW      = 320 // v7.1 pill + Ask Orbital box only
	AskLogicalH      = 236 // v7.23.3: brain row + connect strip + composer fit
	OrbLogicalW      = 48  // v7.8 idle tiny orb, hover/wake expands
	OrbLogicalH      = 48
	BigLogicalW      = 1100 // v7.23 big chat window (sidebar + chat)
	BigLogicalH      = 720
)

// Min/max logical band per state. The restyle loop clamps the real window
// into this band: below the minimum is the photo-1 tiny strip, above the
// maximum is the photo-2 maximized/fullscreen page. Neither may persist.
func LogicalBand(s PillState) (minW, minH, maxW, maxH int) {
	switch s {
	case PillBig:
		return 720, 480, 10000, 10000 // user drag-resize any size above min
	case PillExpanded:
		return 300, 340, 360, 480
	case PillAsk:
		return 300, 220, 340, 252
	case PillBar, PillListening, PillWorking:
		return 264, 46, 304, 60
	default: // orb
		return 44, 44, 56, 56
	}
}

// NormalizeDPI clamps a reported DPI to a sane range (0/unknown -> 96).
func NormalizeDPI(dpi int) int {
	if dpi <= 0 {
		return 96
	}
	if dpi < 72 {
		return 72
	}
	if dpi > 384 {
		return 384
	}
	return dpi
}

// ScaleLogical converts logical px to physical px at dpi, rounding to
// nearest. 340x440 @100%, 425x550 @125%, 510x660 @150%.
func ScaleLogical(v, dpi int) int {
	dpi = NormalizeDPI(dpi)
	return (v*dpi + 48) / 96
}

// PhysicalSize is the target physical window size for a state at dpi,
// clamped to the screen (leaving a small margin) so a short/small screen
// never clips the panel off-screen; the panel scrolls inside instead.
func PhysicalSize(s PillState, dpi, screenW, screenH int) (w, h int) {
	lw, lh := PillSize(s)
	w, h = ScaleLogical(lw, dpi), ScaleLogical(lh, dpi)
	return ClampPhysicalSize(s, dpi, screenW, screenH, w, h)
}

// ClampPhysicalSize forces (w,h) into the state's DPI-scaled min/max band
// and inside the screen. This is the anti-strip / anti-maximize clamp the
// restyle loop applies whenever the real window drifts outside the band.
func ClampPhysicalSize(s PillState, dpi, screenW, screenH, w, h int) (int, int) {
	minLW, minLH, maxLW, maxLH := LogicalBand(s)
	minW, minH := ScaleLogical(minLW, dpi), ScaleLogical(minLH, dpi)
	maxW, maxH := ScaleLogical(maxLW, dpi), ScaleLogical(maxLH, dpi)
	if screenW > 0 && maxW > screenW-16 {
		maxW = screenW - 16
	}
	if screenH > 0 && maxH > screenH-24 {
		maxH = screenH - 24
	}
	// On a very small screen the screen cap wins over the band minimum.
	// Panel/Ask never collapse to a strip (320x240 floor); the tiny
	// orb/pill keep their own small floor so they stay tiny (v7.8).
	if s == PillExpanded || s == PillAsk || s == PillBig {
		if maxW < 320 {
			maxW = 320
		}
		if maxH < 240 {
			maxH = 240
		}
	}
	if minW > maxW {
		minW = maxW
	}
	if minH > maxH {
		minH = maxH
	}
	return clamp(w, minW, maxW), clamp(h, minH, maxH)
}

// SizeInBand reports whether a physical size is inside the state's band
// (the restyle loop only intervenes when this is false, so it never fights
// the user dragging or a legitimate state resize).
func SizeInBand(s PillState, dpi, screenW, screenH, w, h int) bool {
	cw, ch := ClampPhysicalSize(s, dpi, screenW, screenH, w, h)
	return cw == w && ch == h
}

// Win32 style bits (duplicated as pure constants so the strip logic is
// testable off Windows; manager_windows.go uses the same values).
const (
	StylePopup       = 0x80000000
	StyleVisible     = 0x10000000
	StyleCaption     = 0x00C00000
	StyleThickFrame  = 0x00040000
	StyleMinimizeBox = 0x00020000
	StyleMaximizeBox = 0x00010000
	StyleSysMenu     = 0x00080000
)

// Win32 extended-style bits + z-order (pure, testable off Windows).
const (
	ExStyleTopmost    = 0x00000008 // WS_EX_TOPMOST
	ExStyleToolWindow = 0x00000080 // WS_EX_TOOLWINDOW (no taskbar button)
	ExStyleAppWindow  = 0x00040000 // WS_EX_APPWINDOW (taskbar button)
	ExStyleNoActivate = 0x08000000 // WS_EX_NOACTIVATE (never steals focus)
	ZOrderTopmost     = -1         // HWND_TOPMOST
	ZOrderNoTopmost   = -2         // HWND_NOTOPMOST
)

// IsNormalWindowState: v7.23.3 — the big chat window is a NORMAL
// window (taskbar button, not always-on-top, minimize/maximize/close
// like any app). Orb/pill/ask/expanded stay floating topmost
// tool-windows with no taskbar button. One HWND serves every mode,
// so the ex-style must flip with the state, every time.
func IsNormalWindowState(s PillState) bool { return s == PillBig }

// WindowExStyle returns the ex-style for state: big clears
// TOPMOST|TOOLWINDOW and adds APPWINDOW; every floating state does
// the reverse. The orb additionally carries WS_EX_NOACTIVATE so
// showing/clicking it never steals keyboard focus from the app the
// user is working in (Arena audit); every state with a text box
// clears NOACTIVATE so typing activates normally. Other bits
// (layered etc.) are preserved.
func WindowExStyle(s PillState, ex uint32) uint32 {
	if IsNormalWindowState(s) {
		return (ex &^ (ExStyleTopmost | ExStyleToolWindow | ExStyleNoActivate)) | ExStyleAppWindow
	}
	out := (ex | ExStyleTopmost | ExStyleToolWindow) &^ ExStyleAppWindow
	if s == PillOrb {
		out |= ExStyleNoActivate
	} else {
		out &^= ExStyleNoActivate
	}
	return out
}

// ExStyleMatchesState reports ex-style drift for the enforce loop.
func ExStyleMatchesState(s PillState, ex uint32) bool {
	return WindowExStyle(s, ex) == ex
}

// ZOrderFor is the SetWindowPos insert-after for state: floating
// states pin topmost; big explicitly drops out of the topmost band.
func ZOrderFor(s PillState) int {
	if IsNormalWindowState(s) {
		return ZOrderNoTopmost
	}
	return ZOrderTopmost
}

// FramelessStyle strips caption/thick-frame/min/max/sysmenu (maximize is
// disabled, so photo 2's fullscreen state cannot be re-entered from the
// titlebar) and forces popup+visible for the floating panel.
func FramelessStyle(style uint32) uint32 {
	return (style &^ (StyleCaption | StyleThickFrame | StyleMinimizeBox |
		StyleMaximizeBox | StyleSysMenu)) | StylePopup | StyleVisible
}

// FallbackStyle is for when frameless restyle cannot be verified: keep a
// normal, usable window (caption + close stay, so the user is never stuck)
// but still remove the maximize box so it cannot go fullscreen-white.
func FallbackStyle(style uint32) uint32 {
	return (style &^ StyleMaximizeBox) | StyleVisible
}

// StyleIsFrameless verifies a re-read style really lost its frame/maximize.
func StyleIsFrameless(style uint32) bool {
	return style&(StyleCaption|StyleThickFrame|StyleMaximizeBox) == 0 &&
		style&StylePopup != 0
}

// WindowStyleFor: big normal window keeps WS_THICKFRAME so the user
// can drag every edge/corner to resize (no caption: own titlebar);
// floating states stay fully frameless (fixed size).
func WindowStyleFor(s PillState, style uint32) uint32 {
	out := FramelessStyle(style)
	if IsNormalWindowState(s) {
		out |= StyleThickFrame
	}
	return out
}

// StyleMatchesState verifies the style bits for the state.
func StyleMatchesState(s PillState, style uint32) bool {
	if style&StylePopup == 0 || style&(StyleCaption|StyleMaximizeBox) != 0 {
		return false
	}
	if IsNormalWindowState(s) {
		return style&StyleThickFrame != 0
	}
	return style&StyleThickFrame == 0
}

// IsBrowserWindowClass: Edge/Chrome top-level app windows are
// Chrome_WidgetWin_0/1. Anything else with "Orbital" in the title (Explorer
// folder, editor, another app) must never be restyled.
func IsBrowserWindowClass(class string) bool {
	return strings.HasPrefix(class, "Chrome_WidgetWin_")
}

// WindowCandidate is one enumerated top-level window.
type WindowCandidate struct {
	Hwnd    uintptr
	PID     uint32
	Visible bool
	Class   string
	Title   string
}

// SelectWindowCandidate picks the Orbital app window: visible + browser
// class + title match, and when the launched browser PID is known the PID
// must match exactly (a same-title window from another process is never
// styled). Returns 0 when nothing qualifies — caller retries/falls back
// instead of styling the wrong window.
func SelectWindowCandidate(cands []WindowCandidate, titleSubstr string, browserPID uint32) uintptr {
	needle := strings.ToLower(strings.TrimSpace(titleSubstr))
	for _, c := range cands {
		if !c.Visible || c.Hwnd == 0 {
			continue
		}
		if !IsBrowserWindowClass(c.Class) {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(c.Title), needle) {
			continue
		}
		if browserPID != 0 && c.PID != browserPID {
			continue
		}
		return c.Hwnd
	}
	return 0
}

// ClampToVirtual clamps a window position (x, y) for a winW x winH
// window inside the virtual screen rect (vx, vy, vw, vh), whose origin
// is negative when a monitor sits left of/above the primary. Clamping
// to the primary screen alone (0..screenW) made a window dragged to a
// second monitor snap back to the primary on the next enforce pass.
// Degenerate virtual sizes fall back to the primary-origin rect.
func ClampToVirtual(vx, vy, vw, vh, winW, winH, x, y int) (int, int) {
	if vw <= 0 {
		vx, vw = 0, 1920
	}
	if vh <= 0 {
		vy, vh = 0, 1080
	}
	return clamp(x, vx, vx+max(0, vw-winW)), clamp(y, vy, vy+max(0, vh-winH))
}

// EaseOutCubic: native window morph progress (v7.28.14). Fast start,
// gentle settle — the window grows like a water drop, never jumps.
func EaseOutCubic(t float64) float64 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	u := 1 - t
	return 1 - u*u*u
}

// LerpInt interpolates a rect coordinate at eased progress t.
func LerpInt(a, b int, t float64) int {
	return a + int(float64(b-a)*EaseOutCubic(t)+0.5)
}
