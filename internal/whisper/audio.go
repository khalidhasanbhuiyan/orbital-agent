package whisper

import (
	"encoding/binary"
	"errors"
	"math"
)

// Audio processing (v4.4, "heard sound, could not make out words"):
// verify/resample to 16kHz mono PCM16, trim silence (±300ms pad),
// gain-normalize peak to -3dBFS with a cap so noise is not amplified
// into fake speech. Distinct errors let UI say exactly what failed.
var (
	ErrEngineMissing = errors.New("voice engine is not installed; download a voice model first")
	ErrModelMissing  = errors.New("no voice model is installed; download a voice model first")
	ErrModelCorrupt  = errors.New("voice model is corrupt; re-download/repair it in Settings")
	ErrAudioInvalid  = errors.New("invalid WAV audio")
	ErrTooQuiet      = errors.New("audio too quiet / no speech detected")
	ErrTimeout       = errors.New("transcription timed out")
	ErrEmpty         = errors.New("no words recognized")
	ErrStopped       = errors.New("transcription stopped")
)

// ClassifyError returns stable code + Bangla + English for UI.
func ClassifyError(err error) (string, string, string) {
	switch {
	case errors.Is(err, ErrEngineMissing):
		return "engine_missing", "ভয়েস ইঞ্জিন নেই। Settings থেকে মডেল ডাউনলোড করুন।", err.Error()
	case errors.Is(err, ErrModelMissing):
		return "model_missing", "ভয়েস মডেল নেই। Settings থেকে ডাউনলোড করুন।", err.Error()
	case errors.Is(err, ErrModelCorrupt):
		return "model_corrupt", "ভয়েস মডেল নষ্ট। Settings থেকে আবার ডাউনলোড (repair) করুন।", err.Error()
	case errors.Is(err, ErrTooQuiet):
		return "too_quiet", "শব্দ খুব কম শুনেছি। মাইকের কাছে এসে আবার বলুন।", err.Error()
	case errors.Is(err, ErrTimeout):
		return "timeout", "শুনতে বেশি সময় লাগছে। আবার চেষ্টা করুন।", err.Error()
	case errors.Is(err, ErrEmpty):
		return "empty", "শব্দ শুনেছি কিন্তু কথা বুঝতে পারিনি। আবার স্পষ্ট করে বলুন।", err.Error()
	case errors.Is(err, ErrStopped):
		return "stopped", "থামানো হয়েছে।", err.Error()
	case errors.Is(err, ErrAudioInvalid):
		return "audio_invalid", "অডিও ঠিকমতো আসেনি। আবার বলুন।", err.Error()
	default:
		return "failed", "ভয়েস কাজ করেনি। আবার চেষ্টা করুন।", err.Error()
	}
}

type wavInfo struct {
	channels, rate, bits, format int
	data                         []byte
}

func parseWAV(b []byte) (wavInfo, error) {
	var w wavInfo
	if err := validateWAV(b); err != nil {
		return w, ErrAudioInvalid
	}
	end := int(binary.LittleEndian.Uint32(b[4:8])) + 8
	for off := 12; off+8 <= end; {
		id := string(b[off : off+4])
		size := int(binary.LittleEndian.Uint32(b[off+4 : off+8]))
		body := off + 8
		switch id {
		case "fmt ":
			w.format = int(binary.LittleEndian.Uint16(b[body:]))
			w.channels = int(binary.LittleEndian.Uint16(b[body+2:]))
			w.rate = int(binary.LittleEndian.Uint32(b[body+4:]))
			w.bits = int(binary.LittleEndian.Uint16(b[body+14:]))
		case "data":
			w.data = b[body : body+size]
		}
		off = body + size + (size & 1)
	}
	if w.channels == 0 || w.rate == 0 || len(w.data) == 0 {
		return w, ErrAudioInvalid
	}
	return w, nil
}

// decodeMono returns float samples in [-1,1], downmixed.
func decodeMono(w wavInfo) []float64 {
	bytesPer := w.bits / 8
	if bytesPer == 0 {
		return nil
	}
	frames := len(w.data) / (bytesPer * w.channels)
	out := make([]float64, frames)
	for i := 0; i < frames; i++ {
		sum := 0.0
		for c := 0; c < w.channels; c++ {
			off := (i*w.channels + c) * bytesPer
			d := w.data[off : off+bytesPer]
			var v float64
			switch {
			case w.format == 3 && w.bits == 32:
				v = float64(math.Float32frombits(binary.LittleEndian.Uint32(d)))
			case w.bits == 8:
				v = (float64(d[0]) - 128) / 128
			case w.bits == 16:
				v = float64(int16(binary.LittleEndian.Uint16(d))) / 32768
			case w.bits == 24:
				n := int32(d[0]) | int32(d[1])<<8 | int32(d[2])<<16
				if n&0x800000 != 0 {
					n |= ^0xffffff
				}
				v = float64(n) / 8388608
			case w.bits == 32:
				v = float64(int32(binary.LittleEndian.Uint32(d))) / 2147483648
			}
			sum += v
		}
		out[i] = sum / float64(w.channels)
	}
	return out
}

func resample16k(in []float64, rate int) []float64 {
	if rate == 16000 || len(in) == 0 {
		return in
	}
	n := int(float64(len(in)) * 16000 / float64(rate))
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		pos := float64(i) * float64(rate) / 16000
		j := int(pos)
		frac := pos - float64(j)
		if j+1 < len(in) {
			out[i] = in[j]*(1-frac) + in[j+1]*frac
		} else if j < len(in) {
			out[i] = in[j]
		}
	}
	return out
}

type AudioStats struct {
	Peak, RMS   float64
	Rate        int
	DurationSec float64
}

// ProcessWAV normalizes to 16k mono PCM16 WAV. boost raises gain cap
// for the empty-transcript retry.
func ProcessWAV(wav []byte, boost bool) ([]byte, AudioStats, error) {
	w, err := parseWAV(wav)
	if err != nil {
		return nil, AudioStats{}, err
	}
	samples := resample16k(decodeMono(w), w.rate)
	samples = cleanVoice(samples) // v7.28.1: DC + rumble + noise gate
	if len(samples) < 1600 {      // <0.1s
		return nil, AudioStats{}, ErrTooQuiet
	}
	peak, sumSq := 0.0, 0.0
	for _, s := range samples {
		if a := math.Abs(s); a > peak {
			peak = a
		}
		sumSq += s * s
	}
	stats := AudioStats{Peak: peak, RMS: math.Sqrt(sumSq / float64(len(samples))), Rate: 16000,
		DurationSec: float64(len(samples)) / 16000}
	if peak < 0.003 { // ~-50dBFS: silence/noise floor, not speech
		return nil, stats, ErrTooQuiet
	}
	// Trim silence, keep ±300ms pad.
	// Threshold must stay below the peak: with a fixed 0.01 floor a
	// quiet clip (peak 0.003-0.01, above the too-quiet gate) never
	// crossed it, the scan ran to the end, and only the last 0.3s
	// tail survived — the actual speech was trimmed away.
	thresh := math.Max(math.Min(0.01, peak*0.5), peak*0.08)
	first, last := 0, len(samples)-1
	for first < len(samples) && math.Abs(samples[first]) < thresh {
		first++
	}
	for last > first && math.Abs(samples[last]) < thresh {
		last--
	}
	pad := 4800
	first = max(0, first-pad)
	last = min(len(samples)-1, last+pad)
	samples = samples[first : last+1]
	// Gain to -3dBFS, capped.
	gain := 0.708 / peak
	capGain := 12.0
	if boost {
		capGain = 30
	}
	if gain > capGain {
		gain = capGain
	}
	if gain < 1 && !boost {
		gain = math.Max(gain, 0.5)
	}
	out := make([]byte, 44+len(samples)*2)
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(36+len(samples)*2))
	copy(out[8:16], "WAVEfmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16)
	binary.LittleEndian.PutUint16(out[20:22], 1)
	binary.LittleEndian.PutUint16(out[22:24], 1)
	binary.LittleEndian.PutUint32(out[24:28], 16000)
	binary.LittleEndian.PutUint32(out[28:32], 32000)
	binary.LittleEndian.PutUint16(out[32:34], 2)
	binary.LittleEndian.PutUint16(out[34:36], 16)
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], uint32(len(samples)*2))
	for i, s := range samples {
		v := s * gain
		if v > 0.99 {
			v = 0.99
		} else if v < -0.99 {
			v = -0.99
		}
		binary.LittleEndian.PutUint16(out[44+i*2:], uint16(int16(v*32767)))
	}
	return out, stats, nil
}

// cleanVoice: open-source VAD/noise practice (Silero-style gating,
// own code): remove DC offset, 80Hz one-pole high-pass (fan/rumble),
// gentle noise gate below the estimated noise floor. Speech untouched.
func cleanVoice(in []float64) []float64 {
	if len(in) == 0 {
		return in
	}
	mean := 0.0
	for _, s := range in {
		mean += s
	}
	mean /= float64(len(in))
	out := make([]float64, len(in))
	alpha := 0.969 // ~80Hz at 16kHz
	var prevIn, prevOut float64
	for i, s := range in {
		s -= mean
		y := alpha * (prevOut + s - prevIn)
		prevIn, prevOut = s, y
		out[i] = y
	}
	// Noise floor: RMS of quietest 10% of 20ms frames; gate at 1.5x.
	frame := 320
	var rms []float64
	for i := 0; i+frame <= len(out); i += frame {
		sum := 0.0
		for _, s := range out[i : i+frame] {
			sum += s * s
		}
		rms = append(rms, math.Sqrt(sum/float64(frame)))
	}
	if len(rms) >= 10 {
		sorted := append([]float64(nil), rms...)
		for i := 0; i < len(sorted); i++ {
			for j := i + 1; j < len(sorted); j++ {
				if sorted[j] < sorted[i] {
					sorted[i], sorted[j] = sorted[j], sorted[i]
				}
			}
		}
		floor := sorted[len(sorted)/10] * 1.5
		if floor > 0.002 && floor < 0.05 {
			for i, s := range out {
				if math.Abs(s) < floor {
					out[i] = s * 0.25
				}
			}
		}
	}
	return out
}
