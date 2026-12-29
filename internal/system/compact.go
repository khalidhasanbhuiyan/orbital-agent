package system

import (
	"fmt"
	"image"
)

// CaptureSafeCompact is CaptureSafe bounded for tunnel transport
// (v5.8): desktop_observe through a quick tunnel died with
// IncompleteRead on large chunked responses. The frame is captured
// once, then re-encoded at falling quality / width until the JPEG
// fits maxBytes, so the JSON-RPC response stays small enough to
// arrive whole. Privacy masking is identical to CaptureSafe.
func CaptureSafeCompact(maxWidth, maxBytes int) (*ScreenFrame, error) {
	if maxWidth < 320 || maxWidth > 960 {
		maxWidth = 960
	}
	if maxBytes <= 0 {
		maxBytes = 9_000
	}
	img, srcW, srcH, simulated, err := CaptureSafeImage(maxWidth)
	if err != nil {
		return nil, err
	}
	if img == nil {
		return PlaceholderFrame(maxWidth, 55, "private"), nil
	}
	return encodeCompact(img, srcW, srcH, simulated, maxBytes)
}

func encodeCompact(img *image.RGBA, srcW, srcH int, simulated bool, maxBytes int) (*ScreenFrame, error) {
	// Quality first (keeps text readable), then width.
	// v5.9: trycloudflare truncates ~64KB responses even with
	// Content-Length (real test: IncompleteRead 65536 + 9377 more).
	// Budget is for the whole JSON (base64 inflates JPEG by 4/3),
	// so callers pass ~24KB JPEG => ~32KB base64 + stats/windows
	// text stays under 40KB total. Fall to small widths/quality
	// until it fits; a complete small frame beats a truncated big one.
	steps := []struct {
		width   int // 0 = captured width
		quality int
	}{
		{0, 55}, {800, 48}, {640, 42}, {560, 38}, {480, 34},
		{400, 30}, {320, 26}, {256, 22}, {192, 18},
		{160, 14}, {128, 10}, {96, 8}, // retry smaller before giving up
	}
	var smallest *ScreenFrame
	for _, st := range steps {
		frameImg := img
		if st.width > 0 && img.Bounds().Dx() > st.width {
			frameImg = downscaleRGBA(img, st.width)
		}
		f, err := EncodeFrame(frameImg, srcW, srcH, st.quality, simulated)
		if err != nil {
			return nil, err
		}
		if smallest == nil || len(f.JPEG) < len(smallest.JPEG) {
			smallest = f
		}
		if len(f.JPEG) <= maxBytes {
			return f, nil
		}
	}
	// Never hand back an oversize frame silently: the tunnel would
	// truncate it mid-JSON. A clear error beats a corrupt observe.
	if smallest == nil || len(smallest.JPEG) > maxBytes {
		got := 0
		if smallest != nil {
			got = len(smallest.JPEG)
		}
		return nil, fmt.Errorf("compact frame %d bytes over %d byte budget", got, maxBytes)
	}
	return smallest, nil
}

// downscaleRGBA is a small nearest-neighbour downscale (no external
// imaging dependency); good enough for an observe thumbnail.
func downscaleRGBA(src *image.RGBA, targetW int) *image.RGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if targetW <= 0 || sw <= targetW {
		return src
	}
	th := sh * targetW / sw
	if th < 1 {
		th = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, targetW, th))
	for y := 0; y < th; y++ {
		sy := sb.Min.Y + y*sh/th
		for x := 0; x < targetW; x++ {
			sx := sb.Min.X + x*sw/targetW
			dst.SetRGBA(x, y, src.RGBAAt(sx, sy))
		}
	}
	return dst
}
