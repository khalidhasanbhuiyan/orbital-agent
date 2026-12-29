package system

import (
	"bytes"
	"image"
	"image/jpeg"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// ScreenFrame holds a single captured desktop frame.
type ScreenFrame struct {
	JPEG         []byte    `json:"-"`
	Width        int       `json:"width"`
	Height       int       `json:"height"`
	SourceWidth  int       `json:"sourceWidth"`
	SourceHeight int       `json:"sourceHeight"`
	CapturedAt   time.Time `json:"capturedAt"`
	Simulated    bool      `json:"simulated"`
}

// WindowInfo describes an open top-level desktop window.
type WindowInfo struct {
	Handle string `json:"handle"`
	Title  string `json:"title"`
	Active bool   `json:"active"`
	X      int    `json:"x,omitempty"`
	Y      int    `json:"y,omitempty"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

// SystemStats holds live laptop health metrics.
type SystemStats struct {
	OS             string  `json:"os"`
	Arch           string  `json:"arch"`
	Hostname       string  `json:"hostname"`
	CPUCount       int     `json:"cpuCount"`
	MemoryUsedMB   uint64  `json:"memoryUsedMb"`
	MemoryTotalMB  uint64  `json:"memoryTotalMb"`
	MemoryPercent  float64 `json:"memoryPercent"`
	BatteryPercent int     `json:"batteryPercent"` // -1 if unavailable
	Charging       bool    `json:"charging"`
	BatterySaver   bool    `json:"batterySaver,omitempty"`
	Locked         bool    `json:"locked,omitempty"`
	ScreenWidth    int     `json:"screenWidth"`
	ScreenHeight   int     `json:"screenHeight"`
	CursorX        int     `json:"cursorX"`
	CursorY        int     `json:"cursorY"`
	ActiveWindow   string  `json:"activeWindow"`
	ControlsLive   bool    `json:"controlsLive"`
	Timestamp      string  `json:"timestamp"`
}

// Action outcomes (Arena audit): OK keeps its legacy meaning
// ("the action was dispatched / no error"), Outcome says honestly
// whether success was verified.
const (
	OutcomeSucceeded = "succeeded" // verified done
	OutcomeFailed    = "failed"    // known not done
	OutcomeUnknown   = "unknown"   // dispatched, effect unverified
)

// ActionResult reports the outcome of a laptop-control action.
type ActionResult struct {
	OK        bool   `json:"ok"`
	Action    string `json:"action"`
	Message   string `json:"message"`
	MessageBN string `json:"messageBn,omitempty"`
	Output    string `json:"output,omitempty"`
	// Outcome: succeeded|failed|unknown (see FinalizeOutcome).
	Outcome string `json:"outcome,omitempty"`
	// ID is the ActionGate monotonic action ID, when gated.
	ID uint64 `json:"id,omitempty"`
}

// unverifiedActions are dispatch-only: SendInput accepting the
// events does not prove the target app acted on them.
var unverifiedActions = map[string]bool{
	"click": true, "click_at": true, "type": true, "hotkey": true,
	"scroll": true, "media": true,
	// "open" defaults to unknown too: a launch is only succeeded
	// when the opener verified a window and said so explicitly.
	"open": true,
}

// FinalizeOutcome fills Outcome when the producer did not set it:
// failure is failed; verified actions are succeeded; dispatch-only
// actions (click/type/hotkey/scroll/media/open-unverified, window
// close/minimize/maximize) are unknown. OK is never changed.
func (r ActionResult) FinalizeOutcome() ActionResult {
	if r.Outcome != "" {
		return r
	}
	if !r.OK {
		r.Outcome = OutcomeFailed
		return r
	}
	action := strings.ToLower(strings.TrimSpace(r.Action))
	if unverifiedActions[action] {
		r.Outcome = OutcomeUnknown
		return r
	}
	if strings.HasPrefix(action, "window:") && action != "window:focus" {
		r.Outcome = OutcomeUnknown
		return r
	}
	if action == "close_app" {
		r.Outcome = OutcomeUnknown
		return r
	}
	r.Outcome = OutcomeSucceeded
	return r
}

var jpegBufPool = sync.Pool{New: func() any { return new(bytes.Buffer) }}

func encodeJPEG(img image.Image, quality int) ([]byte, error) {
	// Low qualities are real compact-observe steps (26/22/18/...);
	// clamping them back to 30 defeated the byte budget.
	if quality < 1 {
		quality = 1
	} else if quality > 95 {
		quality = 95
	}
	buf := jpegBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer func() {
		if buf.Cap() <= 256<<10 {
			jpegBufPool.Put(buf)
		}
	}() // v6.1 don't retain huge buffers
	if err := jpeg.Encode(buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return append([]byte(nil), buf.Bytes()...), nil
}

// BatteryFeedProfile lowers feed fps/width on low battery (not charging).
// Returns fps,width caps to apply on top of user/RAM settings.
func BatteryFeedProfile(batteryPercent int, charging bool) (fps, width int) {
	if charging || batteryPercent < 0 {
		return 5, 960
	}
	switch {
	case batteryPercent < 15:
		return 1, 640
	case batteryPercent < 30:
		return 2, 640
	default:
		return 5, 960
	}
}

type boundedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (w *boundedBuffer) Write(p []byte) (int, error) {
	if room := w.limit - w.buf.Len(); room > 0 {
		if len(p) > room {
			w.buf.Write(p[:room])
		} else {
			w.buf.Write(p)
		}
	}
	return len(p), nil
}

// runBounded runs cmd capturing at most limit bytes (no unbounded output).
func runBounded(cmd *exec.Cmd, limit int) ([]byte, error) {
	buf := &boundedBuffer{limit: limit}
	cmd.Stdout = buf
	cmd.Stderr = buf
	err := cmd.Run()
	return buf.buf.Bytes(), err
}

// TruncateUTF8 cuts s to at most maxBytes without splitting a rune,
// so Bangla titles/text never end in a corrupted half-character.
// Byte budget (not rune count) is preserved for tunnel-size limits.
func TruncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := s[:maxBytes]
	for len(cut) > 0 {
		if r, size := utf8.DecodeLastRuneInString(cut); r != utf8.RuneError || size > 1 {
			break
		}
		cut = cut[:len(cut)-1]
	}
	return cut
}

func truncateOut(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 4000 {
		return TruncateUTF8(s, 4000) + "\n...(truncated)"
	}
	return s
}
