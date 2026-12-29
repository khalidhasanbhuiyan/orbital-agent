package whisper

import (
	"encoding/binary"
	"math"
	"testing"
)

func makeWAV(rate, channels int, amp float64, secs float64) []byte {
	frames := int(float64(rate) * secs)
	data := make([]byte, frames*channels*2)
	for i := 0; i < frames; i++ {
		v := int16(amp * 32767 * math.Sin(2*math.Pi*440*float64(i)/float64(rate)))
		for c := 0; c < channels; c++ {
			binary.LittleEndian.PutUint16(data[(i*channels+c)*2:], uint16(v))
		}
	}
	out := make([]byte, 44+len(data))
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(36+len(data)))
	copy(out[8:16], "WAVEfmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16)
	binary.LittleEndian.PutUint16(out[20:22], 1)
	binary.LittleEndian.PutUint16(out[22:24], uint16(channels))
	binary.LittleEndian.PutUint32(out[24:28], uint32(rate))
	binary.LittleEndian.PutUint32(out[28:32], uint32(rate*channels*2))
	binary.LittleEndian.PutUint16(out[32:34], uint16(channels*2))
	binary.LittleEndian.PutUint16(out[34:36], 16)
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], uint32(len(data)))
	copy(out[44:], data)
	return out
}

func TestProcessWAVResampleNormalize(t *testing.T) {
	out, stats, err := ProcessWAV(makeWAV(48000, 2, 0.05, 1), false)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Rate != 16000 {
		t.Fatal("must resample 16k")
	}
	if got := binary.LittleEndian.Uint32(out[24:28]); got != 16000 {
		t.Fatalf("header rate %d", got)
	}
	if got := binary.LittleEndian.Uint16(out[22:24]); got != 1 {
		t.Fatal("must be mono")
	}
	// Quiet 0.05 peak normalized up toward -3dBFS.
	peak := 0.0
	for i := 44; i+1 < len(out); i += 2 {
		v := math.Abs(float64(int16(binary.LittleEndian.Uint16(out[i:]))) / 32768)
		if v > peak {
			peak = v
		}
	}
	if peak < 0.5 {
		t.Fatalf("gain normalize failed peak=%f", peak)
	}
	if _, _, err := ProcessWAV(makeWAV(16000, 1, 0.0005, 1), false); err != ErrTooQuiet {
		t.Fatalf("silence must be too_quiet, got %v", err)
	}
	if _, _, err := ProcessWAV([]byte("nope"), false); err != ErrAudioInvalid {
		t.Fatalf("invalid must be distinct, got %v", err)
	}
	for _, e := range []error{ErrEngineMissing, ErrModelMissing, ErrModelCorrupt, ErrTimeout, ErrEmpty} {
		code, bn, _ := ClassifyError(e)
		if code == "" || code == "failed" || bn == "" {
			t.Fatalf("distinct Bangla classification for %v: %s", e, code)
		}
	}
}
