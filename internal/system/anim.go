package system

import "math"

// v7.26 animation layer (Freefall-inspired companion motion, MIT —
// see NOTICE-freefall.txt; own implementation): eased cursor glide,
// click pulse, smooth scroll. Pure math here so it is testable on
// every platform; Windows input code consumes it.

// EaseInOutCubic: slow start, fast middle, gentle landing — the
// companion "flies to the spot" instead of teleporting.
func EaseInOutCubic(t float64) float64 {
	if t < 0 {
		t = 0
	}
	if t > 1 {
		t = 1
	}
	if t < 0.5 {
		return 4 * t * t * t
	}
	return 1 - math.Pow(-2*t+2, 3)/2
}

// GlideDurationMs scales with distance, clamped so short hops stay
// snappy and long flights never feel sluggish.
func GlideDurationMs(dist float64) int {
	ms := 450 + dist*0.45
	if ms < 450 {
		ms = 450
	}
	if ms > 950 {
		ms = 950
	}
	return int(ms)
}

// GlidePoint is the eased position at fraction t of the flight.
func GlidePoint(x0, y0, x1, y1 int, t float64) (int, int) {
	e := EaseInOutCubic(t)
	// Gentle arc (Freefall-like flight, not a straight teleport line):
	// perpendicular bow peaks mid-flight, zero at both ends.
	dx, dy := float64(x1-x0), float64(y1-y0)
	dist := math.Hypot(dx, dy)
	bow := 0.0
	if dist > 40 {
		bow = math.Min(90, dist*0.14) * math.Sin(math.Pi*e)
	}
	px, py := 0.0, 0.0
	if dist > 0 {
		px, py = -dy/dist*bow, dx/dist*bow
	}
	return x0 + int(math.Round(dx*e+px)), y0 + int(math.Round(dy*e+py))
}

// CompanionHook receives visible companion animation events from the
// OS input layer so EVERY surface (brain/fast/MCP/Muse/direct) shows
// the blue companion flying + click pulse, not only the HTTP API.
var companionHook func(x, y int, kind string)

func SetCompanionHook(fn func(x, y int, kind string)) { companionHook = fn }

func CompanionEvent(x, y int, kind string) {
	if companionHook != nil {
		companionHook(x, y, kind)
	}
}

// ScrollChunks splits a wheel delta into eased chunks summing
// exactly to delta (smooth scroll, no lost/extra notches).
func ScrollChunks(delta int) []int {
	if delta == 0 {
		return nil
	}
	steps := 8
	if delta > -240 && delta < 240 {
		steps = 5
	}
	chunks := make([]int, 0, steps)
	prev := 0
	for i := 1; i <= steps; i++ {
		cur := int(math.Round(float64(delta) * EaseInOutCubic(float64(i)/float64(steps))))
		if cur != prev {
			chunks = append(chunks, cur-prev)
		}
		prev = cur
	}
	return chunks
}
