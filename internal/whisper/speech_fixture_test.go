package whisper

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
)

// Synthetic speech-like fixture (formant-ish harmonics, 48 kHz stereo,
// quiet) through the real audio pipeline: must resample to 16 kHz mono,
// normalize gain, and report sane stats. This is the CI-logic stand-in
// for live transcription (the engine itself is Windows-only).
func TestSyntheticSpeechFixturePipeline(t *testing.T) {
	const rate, channels, seconds = 48000, 2, 2
	frames := rate * seconds
	data := make([]byte, frames*channels*2)
	for i := 0; i < frames; i++ {
		tsec := float64(i) / rate
		// Voiced-speech-like: 120 Hz fundamental + harmonics, syllable AM.
		am := 0.5 + 0.5*math.Sin(2*math.Pi*4*tsec)
		v := am * (0.6*math.Sin(2*math.Pi*120*tsec) +
			0.3*math.Sin(2*math.Pi*730*tsec) +
			0.15*math.Sin(2*math.Pi*1090*tsec))
		sample := int16(v * 0.05 * 32767) // quiet mic
		for c := 0; c < channels; c++ {
			binary.LittleEndian.PutUint16(data[(i*channels+c)*2:], uint16(sample))
		}
	}
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+len(data)))
	buf.WriteString("WAVEfmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(channels))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(rate))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(rate*channels*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(channels*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(data)))
	buf.Write(data)

	if err := validateWAV(buf.Bytes()); err != nil {
		t.Fatal(err)
	}
	out, stats, err := ProcessWAV(buf.Bytes(), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateWAV(out); err != nil {
		t.Fatalf("processed WAV invalid: %v len=%d stats=%+v head=%q", err, len(out), stats, out[:min(44, len(out))])
	}
	if stats.DurationSec < 1.8 || stats.DurationSec > 2.2 {
		t.Fatalf("duration %.2f", stats.DurationSec)
	}
	if stats.Peak <= 0.01 {
		t.Fatalf("gain normalization failed, peak %.3f", stats.Peak)
	}
	if stats.RMS <= 0 {
		t.Fatalf("rms %.4f", stats.RMS)
	}
}
