package whisper

import (
	"encoding/binary"
	"errors"
	"math"
	"testing"
	"time"
)

// Audit v7.28.2 regressions (voice/orb/window pass).

// Quiet speech (peak between the too-quiet gate and the old fixed
// 0.01 trim threshold) must not be trimmed down to the silent tail.
func TestProcessWAVQuietSpeechNotTrimmedAway(t *testing.T) {
	const rate = 16000
	frames := rate * 2 // 0.5s quiet burst + 1.5s silence
	data := make([]byte, frames*2)
	for i := 0; i < rate/2; i++ {
		v := int16(0.006 * 32767 * math.Sin(2*math.Pi*440*float64(i)/rate))
		binary.LittleEndian.PutUint16(data[i*2:], uint16(v))
	}
	wav := make([]byte, 44+len(data))
	copy(wav[0:4], "RIFF")
	binary.LittleEndian.PutUint32(wav[4:8], uint32(36+len(data)))
	copy(wav[8:16], "WAVEfmt ")
	binary.LittleEndian.PutUint32(wav[16:20], 16)
	binary.LittleEndian.PutUint16(wav[20:22], 1)
	binary.LittleEndian.PutUint16(wav[22:24], 1)
	binary.LittleEndian.PutUint32(wav[24:28], rate)
	binary.LittleEndian.PutUint32(wav[28:32], rate*2)
	binary.LittleEndian.PutUint16(wav[32:34], 2)
	binary.LittleEndian.PutUint16(wav[34:36], 16)
	copy(wav[36:40], "data")
	binary.LittleEndian.PutUint32(wav[40:44], uint32(len(data)))
	copy(wav[44:], data)

	out, stats, err := ProcessWAV(wav, false)
	if err != nil {
		t.Fatalf("quiet speech rejected: %v (peak %f)", err, stats.Peak)
	}
	samples := (len(out) - 44) / 2
	// Burst (8000) + 300ms pad (4800) ≈ 12800; the old bug kept only
	// the last 4800 tail samples.
	if samples < 10000 {
		t.Fatalf("quiet speech trimmed away: %d samples kept, want >=10000", samples)
	}
}

// IEEE-float WAV is only decoded at 32-bit; float16 must be rejected
// instead of being misread as PCM integers.
func TestValidateWAVRejectsFloat16(t *testing.T) {
	wav := makeWAV(16000, 1, 0.2, 0.5)
	binary.LittleEndian.PutUint16(wav[20:22], 3) // IEEE float, bits stay 16
	if err := validateWAV(wav); err == nil {
		t.Fatal("float16 WAV accepted; decoder would misread it as PCM")
	}
	if _, _, err := ProcessWAV(wav, false); !errors.Is(err, ErrAudioInvalid) {
		t.Fatalf("ProcessWAV float16 err = %v, want ErrAudioInvalid", err)
	}
	// Float32 stays valid.
	binary.LittleEndian.PutUint16(wav[34:36], 32)
	if err := validateWAV(wav); err != nil {
		t.Fatalf("float32 WAV rejected: %v", err)
	}
}

// A final transcription queued behind the transcribe lock must not
// start after Stop (CancelTranscribe) fired while it waited.
func TestTranscribeQueuedAfterStopDoesNotRun(t *testing.T) {
	m := New(t.TempDir())
	m.transcribeMu.Lock()
	done := make(chan error, 1)
	go func() {
		_, err := m.Transcribe(validWAV(), "en")
		done <- err
	}()
	// Let the goroutine reach the lock wait (SAPI stub fails fast
	// off Windows; on Windows no engine/model means SAPI primary is
	// attempted first, so poll the generation instead of sleeping
	// blindly is not possible — a short settle is enough here
	// because the lock is held either way before Cancel).
	time.Sleep(150 * time.Millisecond)
	m.CancelTranscribe()
	m.transcribeMu.Unlock()
	select {
	case err := <-done:
		if !errors.Is(err, ErrStopped) {
			t.Fatalf("queued-after-Stop err = %v, want ErrStopped", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Transcribe did not return after Stop")
	}
}

// runSAPI with a stale generation must refuse before invoking SAPI.
func TestRunSAPIStaleGenerationRefused(t *testing.T) {
	m := New(t.TempDir())
	gen := m.currentGen()
	m.CancelTranscribe()
	if _, err := m.runSAPI(validWAV(), "en", gen); !errors.Is(err, ErrStopped) {
		t.Fatalf("runSAPI stale gen err = %v, want ErrStopped", err)
	}
}

// StartRepair must not mutate engine/bundled state while a download
// is in flight (it previously reset/deleted first, then failed).
func TestStartRepairRefusedWhileDownloading(t *testing.T) {
	m := New(t.TempDir())
	m.mu.Lock()
	m.downloading = true
	m.mu.Unlock()
	m.bundledMu.Lock()
	m.bundledDone = true
	m.bundledMu.Unlock()
	if err := m.StartRepair(); err == nil {
		t.Fatal("StartRepair during download must fail")
	}
	m.bundledMu.Lock()
	done := m.bundledDone
	m.bundledMu.Unlock()
	if !done {
		t.Fatal("StartRepair mutated bundled state before refusing")
	}
}
