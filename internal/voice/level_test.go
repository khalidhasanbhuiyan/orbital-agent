package voice

import "testing"

// v3.6: adaptive threshold must hear a quiet mic that v3.5's fixed
// RMS>0.018 / peak>0.09 line missed ("Listening" but heard nothing).

func TestAdaptiveThresholdLowerThanLegacy(t *testing.T) {
	rms, peak := SpeechThreshold(0) // quiet room
	if rms >= LegacyFixedRMS || peak >= LegacyFixedPeak {
		t.Fatalf("quiet-room threshold rms=%.3f peak=%.3f, want below legacy %.3f/%.3f",
			rms, peak, LegacyFixedRMS, LegacyFixedPeak)
	}
	// Quiet speech v3.5 missed is now speech.
	if !IsSpeech(0.01, 0.05, 0.001) {
		t.Error("rms 0.01 / peak 0.05 in quiet room must count as speech")
	}
	if 0.01 > LegacyFixedRMS || 0.05 > LegacyFixedPeak {
		t.Fatal("test premise broken: legacy would have heard it")
	}
	// Silence/noise floor itself is not speech.
	if IsSpeech(0.001, 0.01, 0.001) {
		t.Error("noise floor must not count as speech")
	}
	// Loud room: threshold rises but stays capped/reachable.
	rms, _ = SpeechThreshold(0.01)
	if rms > MaxSpeechRMS {
		t.Errorf("loud-room rms threshold %.3f above cap", rms)
	}
}

func TestNoiseFloorUsesMinimumCapped(t *testing.T) {
	if got := NoiseFloor([]float64{0.02, 0.003, 0.05}); got != 0.003 {
		t.Errorf("floor %.3f, want min 0.003 (speaking during calibration)", got)
	}
	if got := NoiseFloor([]float64{0.5, 0.6}); got != 0.01 {
		t.Errorf("floor %.3f, want cap 0.01", got)
	}
	if got := NoiseFloor(nil); got != 0 {
		t.Errorf("empty floor %.3f, want 0", got)
	}
}

func TestDiagnose(t *testing.T) {
	cases := []struct {
		err  string
		rms  float64
		seen bool
		want string
	}{
		{"NotFoundError", 0, false, DiagNoDevice},
		{"NotAllowedError", 0, false, DiagPermission},
		{"", 0.0005, false, DiagNoSignal},
		{"", 0.004, false, DiagTooQuiet},
		{"", 0.05, true, DiagNotHeard},
	}
	for _, c := range cases {
		if got := Diagnose(c.err, c.rms, c.seen); got != c.want {
			t.Errorf("Diagnose(%q,%.4f,%v)=%s want %s", c.err, c.rms, c.seen, got, c.want)
		}
		bn, en := DiagnoseMessage(c.want)
		if bn == "" || en == "" {
			t.Errorf("diagnosis %s needs Bangla+English message", c.want)
		}
	}
}

func TestMicTestResult(t *testing.T) {
	if MicTestResult(0.05, 0.2) != DiagOK {
		t.Error("speech-level mic test must be ok")
	}
	if MicTestResult(0.0005, 0.001) != DiagNoSignal {
		t.Error("silent mic test must be no_signal")
	}
	if MicTestResult(0.004, 0.02) != DiagTooQuiet {
		t.Error("quiet mic test must be too_quiet")
	}
}
