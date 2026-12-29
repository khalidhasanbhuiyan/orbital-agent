package system

import (
	"image"
	"strings"
	"sync/atomic"
)

// v7.27 select-area/window share (Valen/Anil idea, own code):
// capture scope applied inside CaptureSafeImage after privacy
// masking, so every consumer (Muse bridge, provider vision, live
// feed) sees only the chosen window/area. Fail-closed: a named
// window that is not found yields a placeholder, never full screen.
type shareScope struct {
	kind   string // full|window|area
	window string
	area   [4]int // normalized 0-1000 x,y,w,h
}

var currentShare atomic.Value // shareScope

func SetShareScope(kind, window string, area [4]int) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind != "window" && kind != "area" {
		kind = "full"
	}
	currentShare.Store(shareScope{kind: kind, window: strings.TrimSpace(window), area: area})
}

func ShareScopeKind() string {
	if v := currentShare.Load(); v != nil {
		return v.(shareScope).kind
	}
	return "full"
}

// cropToShareScope crops img (downscaled from srcW x srcH) to the
// selected scope. ok=false means fail-closed placeholder.
func cropToShareScope(img *image.RGBA, srcW, srcH int) (*image.RGBA, bool) {
	v := currentShare.Load()
	if v == nil || img == nil {
		return img, true
	}
	sc := v.(shareScope)
	if sc.kind == "full" {
		return img, true
	}
	b := img.Bounds()
	var rect image.Rectangle
	if sc.kind == "area" {
		x, y, w, h := sc.area[0], sc.area[1], sc.area[2], sc.area[3]
		if w < 20 || h < 20 {
			return nil, false
		}
		rect = image.Rect(b.Dx()*x/1000, b.Dy()*y/1000, b.Dx()*(x+w)/1000, b.Dy()*(y+h)/1000)
	} else { // window by title substring
		found := false
		for _, win := range ListWindows() {
			if sc.window != "" && strings.Contains(strings.ToLower(win.Title), strings.ToLower(sc.window)) && win.Width > 0 && win.Height > 0 {
				sx, sy := float64(b.Dx())/float64(maxInt(srcW, 1)), float64(b.Dy())/float64(maxInt(srcH, 1))
				rect = image.Rect(int(float64(win.X)*sx), int(float64(win.Y)*sy),
					int(float64(win.X+win.Width)*sx), int(float64(win.Y+win.Height)*sy))
				found = true
				break
			}
		}
		if !found {
			return nil, false
		}
	}
	rect = rect.Intersect(b)
	if rect.Dx() < 16 || rect.Dy() < 16 {
		return nil, false
	}
	out := image.NewRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
	for yy := 0; yy < rect.Dy(); yy++ {
		src := img.PixOffset(rect.Min.X, rect.Min.Y+yy)
		dst := out.PixOffset(0, yy)
		copy(out.Pix[dst:dst+rect.Dx()*4], img.Pix[src:src+rect.Dx()*4])
	}
	return out, true
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// v7.27 background mode: pointer position restored after actions so
// the user's cursor ends where it started (Anil background idea).
var backgroundMode atomic.Bool

func SetBackgroundMode(on bool) { backgroundMode.Store(on) }
func BackgroundMode() bool      { return backgroundMode.Load() }
