package system

import (
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"orbital-agent/internal/security"
)

var stoppedFlag atomic.Bool
var agentCursorX, agentCursorY atomic.Int64
var agentCursorAt atomic.Int64 // unix nano of last agent cursor move

func SetStopped(v bool) { stoppedFlag.Store(v) }
func IsStopped() bool   { return stoppedFlag.Load() }
func ActiveBlocked() bool {
	title := GetStats().ActiveWindow
	// Orbital's own window is NOT private content: treating it as
	// blocked made every bridge screenshot taken while Orbital was
	// foreground return the purple placeholder instead of the real
	// screen (v7.28.3 root cause). Own pill rect is masked below.
	if IsOwnTitle(title) {
		return false
	}
	return security.BlockedTitle(title)
}

// IsOwnTitle reports whether a window title is Orbital itself.
func IsOwnTitle(title string) bool {
	low := strings.ToLower(strings.TrimSpace(title))
	return low == "orbital agent" || low == "orbitalagent" || strings.HasPrefix(low, "orbital agent ")
}

// PlaceholderFrame is shown instead of private/stopped content. It contains
// no screen pixels at all.
var placeholderCache sync.Map // key w/quality/reason -> *ScreenFrame (read-only JPEG)

func PlaceholderFrame(maxWidth, quality int, reason string) *ScreenFrame {
	w := maxWidth
	if w < 320 || w > 960 {
		w = 960
	}
	key := fmt.Sprintf("%d/%d/%s", w, quality, reason)
	if cached, ok := placeholderCache.Load(key); ok {
		f := *cached.(*ScreenFrame)
		f.CapturedAt = time.Now()
		return &f
	}
	h := w * 9 / 16
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	bg := color.RGBA{24, 26, 38, 255}
	orb := color.RGBA{124, 92, 255, 255}
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = bg.R, bg.G, bg.B, 255
	}
	cx, cy, r := w/2, h/2, h/6
	for y := cy - r; y <= cy+r; y++ {
		for x := cx - r; x <= cx+r; x++ {
			if (x-cx)*(x-cx)+(y-cy)*(y-cy) <= r*r {
				img.Set(x, y, orb)
			}
		}
	}
	jpg, _ := encodeJPEG(img, quality)
	frame := &ScreenFrame{
		JPEG: jpg, Width: w, Height: h, SourceWidth: w, SourceHeight: h,
		CapturedAt: time.Now(), Simulated: true,
	}
	placeholderCache.Store(key, frame)
	cp := *frame
	return &cp
}

// WindowRect is a visible top-level window: title + screen rect.
type WindowRect struct {
	Title string
	Rect  image.Rectangle
}

// PrivateRects returns the rects of every private window (bank/WhatsApp/
// password/Orbital itself) in wins — foreground or BACKGROUND (audit #6).
func PrivateRects(wins []WindowRect) []image.Rectangle {
	var out []image.Rectangle
	for _, w := range wins {
		if w.Rect.Dx() > 0 && w.Rect.Dy() > 0 && !IsOwnTitle(w.Title) && security.BlockedTitle(w.Title) {
			out = append(out, w.Rect)
		}
	}
	return out
}

// Own-window rects (the pill): registered by main from the UI manager.
// The interface ALWAYS shows in external screenshots/screen share (no
// WDA_EXCLUDEFROMCAPTURE / sharingType=.none). CaptureSafe still masks
// the pill rect in Orbital's OWN vision frames only, so the agent does
// not feed back on its own UI. The full-screen overlay is NOT masked
// (masking it would blank the frame).
var (
	ownRectsMu       sync.RWMutex
	ownRectsProvider func() []image.Rectangle
)

func SetOwnWindowRectProvider(fn func() []image.Rectangle) {
	ownRectsMu.Lock()
	ownRectsProvider = fn
	ownRectsMu.Unlock()
}

func ownWindowRects() []image.Rectangle {
	ownRectsMu.RLock()
	fn := ownRectsProvider
	ownRectsMu.RUnlock()
	if fn == nil {
		return nil
	}
	return fn()
}

// MaskRects paints rects (in source-screen coordinates) over img (which may
// be downscaled from srcW x srcH) with an opaque dark fill + violet border.
// Rects are clipped to the frame; degenerate rects are skipped.
func MaskRects(img *image.RGBA, rects []image.Rectangle, srcW, srcH int) {
	if img == nil || srcW <= 0 || srcH <= 0 {
		return
	}
	b := img.Bounds()
	scaleX := float64(b.Dx()) / float64(srcW)
	scaleY := float64(b.Dy()) / float64(srcH)
	fill := color.RGBA{24, 26, 38, 255}
	border := color.RGBA{124, 92, 255, 255}
	for _, r := range rects {
		x0 := int(float64(r.Min.X) * scaleX)
		y0 := int(float64(r.Min.Y) * scaleY)
		x1 := int(float64(r.Max.X) * scaleX)
		y1 := int(float64(r.Max.Y) * scaleY)
		// Round outward so no private edge pixel survives downscaling.
		if float64(r.Max.X)*scaleX > float64(x1) {
			x1++
		}
		if float64(r.Max.Y)*scaleY > float64(y1) {
			y1++
		}
		clip := image.Rect(x0, y0, x1, y1).Intersect(b)
		if clip.Empty() {
			continue
		}
		for y := clip.Min.Y; y < clip.Max.Y; y++ {
			for x := clip.Min.X; x < clip.Max.X; x++ {
				c := fill
				if x-clip.Min.X < 3 || clip.Max.X-1-x < 3 || y-clip.Min.Y < 3 || clip.Max.Y-1-y < 3 {
					c = border
				}
				img.SetRGBA(x, y, c)
			}
		}
	}
}

// MaskCoverage is the fraction of the source screen covered by rects,
// computed as true UNION area (coordinate compression). The old sum
// double-counted overlaps: Orbital's big window appeared both as a
// private rect and an own rect, pushing coverage over 60% and forcing
// the placeholder even though most of the screen was visible.
func MaskCoverage(rects []image.Rectangle, srcW, srcH int) float64 {
	if srcW <= 0 || srcH <= 0 {
		return 0
	}
	screen := image.Rect(0, 0, srcW, srcH)
	var clipped []image.Rectangle
	xs := []int{0, srcW}
	for _, r := range rects {
		c := r.Intersect(screen)
		if !c.Empty() {
			clipped = append(clipped, c)
			xs = append(xs, c.Min.X, c.Max.X)
		}
	}
	sort.Ints(xs)
	area := 0
	for i := 0; i+1 < len(xs); i++ {
		if xs[i+1] <= xs[i] {
			continue
		}
		type span struct{ y0, y1 int }
		var spans []span
		for _, c := range clipped {
			if c.Min.X <= xs[i] && c.Max.X >= xs[i+1] {
				spans = append(spans, span{c.Min.Y, c.Max.Y})
			}
		}
		sort.Slice(spans, func(a, b int) bool { return spans[a].y0 < spans[b].y0 })
		covered, cur0, cur1 := 0, -1, -1
		for _, sp := range spans {
			if cur0 < 0 {
				cur0, cur1 = sp.y0, sp.y1
			} else if sp.y0 <= cur1 {
				if sp.y1 > cur1 {
					cur1 = sp.y1
				}
			} else {
				covered += cur1 - cur0
				cur0, cur1 = sp.y0, sp.y1
			}
		}
		if cur0 >= 0 {
			covered += cur1 - cur0
		}
		area += (xs[i+1] - xs[i]) * covered
	}
	return float64(area) / float64(srcW*srcH)
}

func maskRectsNow() []image.Rectangle {
	rects := PrivateRects(VisibleWindowRects())
	rects = append(rects, ownWindowRects()...)
	return rects
}

// CaptureSafe is the ONLY capture path callers may use. Blocked foreground
// windows and stopped state yield a placeholder; private BACKGROUND windows
// and Orbital's own pill are masked out of the frame before encoding.
// Rects are collected before AND after capture and unioned (TOCTOU).
// CaptureSafeImage is CaptureSafe before JPEG encoding, so the MJPEG hub
// can frame-diff and skip encoding unchanged frames entirely (battery).
// simulated=true means placeholder (private/stopped): img is nil.
func CaptureSafeImage(maxWidth int) (img *image.RGBA, srcW, srcH int, simulated bool, err error) {
	if IsStopped() || ActiveBlocked() {
		return nil, 0, 0, true, nil
	}
	before := maskRectsNow()
	img, srcW, srcH, simulated, err = captureImage(maxWidth)
	if err != nil {
		return nil, 0, 0, false, err
	}
	if IsStopped() || ActiveBlocked() {
		return nil, 0, 0, true, nil
	}
	rects := append(before, maskRectsNow()...)
	// Never mask Orbital's big/full window: it IS the real screen the
	// user asked to see, and masking it blanked bridge screenshots.
	// Only the small pill/orb rect is masked (feedback-loop guard);
	// ClickGuard still refuses clicks on any own rect.
	rects = filterBigOwnRects(rects, srcW, srcH)
	if MaskCoverage(rects, srcW, srcH) > 0.6 {
		return nil, 0, 0, true, nil
	}
	MaskRects(img, rects, srcW, srcH)
	cropped, ok := cropToShareScope(img, srcW, srcH)
	if !ok {
		return nil, 0, 0, true, nil // selected window gone: fail closed
	}
	return cropped, srcW, srcH, simulated, nil
}

// EncodeFrame JPEG-encodes a captured image (hub path).
func EncodeFrame(img *image.RGBA, srcW, srcH, quality int, simulated bool) (*ScreenFrame, error) {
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

func CaptureSafe(maxWidth, quality int) (*ScreenFrame, error) {
	img, srcW, srcH, simulated, err := CaptureSafeImage(maxWidth)
	if err != nil {
		return nil, err
	}
	if img == nil {
		return PlaceholderFrame(maxWidth, quality, "private"), nil
	}
	return EncodeFrame(img, srcW, srcH, quality, simulated)
}

// SaveScreenshotSafe refuses to write private/stopped frames to disk.
func SaveScreenshotSafe() (string, error) {
	if IsStopped() {
		return "", fmt.Errorf("stopped")
	}
	if ActiveBlocked() {
		return "", fmt.Errorf("private window: screenshot refused")
	}
	frame, err := CaptureSafe(1920, 85)
	if err != nil {
		return "", err
	}
	if frame.Simulated {
		return "", fmt.Errorf("private window: screenshot refused")
	}
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, "Pictures", "OrbitalAgent")
	_ = os.MkdirAll(dir, 0o700)
	path := filepath.Join(dir, "orbital-"+time.Now().Format("20060102-150405")+".jpg")
	if err := os.WriteFile(path, frame.JPEG, 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// HighlightBeforeClick moves the cursor to the target and dwells so the user
// sees where the agent will click.
func HighlightBeforeClick(x, y int) bool {
	return HighlightBeforeClickDwell(x, y, 300*time.Millisecond)
}

// ClickGuard: bounds (virtual desktop sanity), valid button, never own pill.
func ClickGuard(x, y int, button string) (bool, string) {
	return clickGuard(x, y, button, false)
}

// ClickGuardTestPad is ClickGuard for the Settings action self-test pad
// only: the pad lives inside Orbital's own panel by design, so the
// own-pill refusal would make the self-test impossible (user photo
// v4.5: "Refusing to click Orbital's own pill"). Bounds/button checks
// still apply. Never use for agent/MCP clicks.
func ClickGuardTestPad(x, y int, button string) (bool, string) {
	return clickGuard(x, y, button, true)
}

func clickGuard(x, y int, button string, allowOwn bool) (bool, string) {
	switch button {
	case "", "left", "right", "middle":
	default:
		return false, "Invalid mouse button."
	}
	st := SafeStats()
	maxX, maxY := st.ScreenWidth, st.ScreenHeight
	if maxX <= 0 {
		maxX = 1920
	}
	if maxY <= 0 {
		maxY = 1080
	}
	// Allow secondary monitors (negative origin) within sane limits.
	if x < -maxX*3 || x > maxX*4 || y < -maxY*3 || y > maxY*4 {
		return false, "Click coordinates are outside the screen."
	}
	if allowOwn {
		return true, ""
	}
	for _, r := range ownWindowRects() {
		if x >= r.Min.X && x < r.Max.X && y >= r.Min.Y && y < r.Max.Y {
			// Bounds alone misrefuse clicks on OTHER windows that
			// overlap Orbital's rect but are topmost at the point
			// (v7.28.3). Only refuse when Orbital is actually the
			// topmost window there.
			if topmostOwnAt == nil || topmostOwnAt(x, y) {
				return false, "Refusing to click Orbital's own pill."
			}
		}
	}
	return true, ""
}

// HighlightBeforeClickDwell is HighlightBeforeClick with a caller-chosen
// dwell (see ui.ActionSpeed timings: deliberate/balanced/fast). The dwell is
// clamped to [0, 2s] so a bad value can neither skip the highlight entirely
// via a negative sleep nor stall the agent.
// Returns true if the user took over the mouse during the dwell:
// caller must abort the click (wired UserTookOver, audit).
func HighlightBeforeClickDwell(x, y int, dwell time.Duration) bool {
	MoveCursor(x, y)
	MarkAgentCursor(x, y)
	if dwell < 0 {
		dwell = 0
	} else if dwell > 2*time.Second {
		dwell = 2 * time.Second
	}
	deadline := time.Now().Add(dwell)
	for time.Now().Before(deadline) {
		if UserTookOver() {
			return true
		}
		time.Sleep(40 * time.Millisecond)
	}
	return UserTookOver()
}

// ClearAgentCursor forgets the agent cursor mark. Explicit user actions
// (and especially clicking Allow in the Orbital panel, which moves the
// mouse far from the click target) must never be read as takeover —
// that false positive silently ate approved clicks before v4.2.
func ClearAgentCursor() { agentCursorAt.Store(0) }

func MarkAgentCursor(x, y int) {
	agentCursorX.Store(int64(x))
	agentCursorY.Store(int64(y))
	agentCursorAt.Store(time.Now().UnixNano())
}

// UserTookOver reports whether the cursor moved away from where the agent
// last put it (mouse takeover -> agent must pause).
func UserTookOver() bool {
	at := agentCursorAt.Load()
	if at == 0 || time.Since(time.Unix(0, at)) > 10*time.Second {
		return false
	}
	st := GetStats()
	dx := int64(st.CursorX) - agentCursorX.Load()
	dy := int64(st.CursorY) - agentCursorY.Load()
	return dx*dx+dy*dy > 40*40
}

// SafeStats / SafeWindows strip private window titles.
func SafeStats() SystemStats {
	st := GetStats()
	st.ActiveWindow = security.SafeTitle(st.ActiveWindow)
	st.Hostname = ""
	return st
}

func SafeWindows() []WindowInfo {
	wins := ListWindows()
	out := wins[:0]
	for _, w := range wins {
		if security.BlockedTitle(w.Title) {
			continue
		}
		out = append(out, w)
	}
	return out
}

// RAMProfile auto-adapts feed settings to laptop RAM (one universal exe).
// RAMProfile: pill thumbnail never needs >960px/5fps (battery cap);
// RAM only chooses quality within that envelope.
func RAMProfile(totalMB uint64) (fps, maxWidth, quality int, label string) {
	switch {
	case totalMB > 0 && totalMB < 8192:
		return 3, 640, 55, "light"
	case totalMB > 0 && totalMB < 16384:
		return 5, 960, 62, "balanced"
	default:
		return 5, 960, 68, "full"
	}
}

// filterBigOwnRects drops own-window rects covering >25% of the
// screen (big/full window) from masking; small pill/orb stays masked.
func filterBigOwnRects(rects []image.Rectangle, srcW, srcH int) []image.Rectangle {
	own := ownWindowRects()
	if len(own) == 0 || srcW <= 0 || srcH <= 0 {
		return rects
	}
	big := map[image.Rectangle]bool{}
	for _, r := range own {
		if float64(r.Dx()*r.Dy()) > 0.25*float64(srcW*srcH) {
			big[r] = true
		}
	}
	if len(big) == 0 {
		return rects
	}
	out := rects[:0]
	for _, r := range rects {
		if !big[r] {
			out = append(out, r)
		}
	}
	return out
}

// topmostOwnAt is set on Windows: true only when the topmost window
// at the point is Orbital itself.
var topmostOwnAt func(x, y int) bool
