package voice

import "sort"

// v3.6 voice fix (photo 2: "Listening" but "I could not hear anything").
//
// v3.5 used a FIXED speech threshold (RMS > 0.018 or peak > 0.09) with no
// level feedback: a quiet laptop mic, mic gain low, or noise suppression
// eating the signal meant speech never crossed the line, the 30s cap
// silently restarted listening, and the user got no diagnosis. v3.6
// calibrates the room noise floor from the first ticks, lowers the
// threshold adaptively, shows a live RMS meter in the pill, and diagnoses
// device / permission / no-signal / too-quiet in Bangla+English. The JS
// recorder mirrors these exact constants/formulas; this file is the tested
// reference implementation.

const (
	// Fixed v3.5 threshold, kept only so tests can prove v3.6 is lower.
	LegacyFixedRMS  = 0.018
	LegacyFixedPeak = 0.09

	// Adaptive threshold bounds: never above the old fixed line, and low
	// enough for a quiet built-in mic at arm's length.
	MinSpeechRMS  = 0.006
	MaxSpeechRMS  = 0.02
	MinSpeechPeak = 0.03
	MaxSpeechPeak = 0.09

	// Below this max RMS over a whole attempt, the mic delivered
	// effectively digital silence (wrong/muted device, OS privacy block
	// returning zeros, hardware switch) — not merely quiet speech.
	NoSignalRMS = 0.002
)

// NoiseFloor estimates the room/mic noise floor from calibration RMS
// samples (first ~0.7s of listening). The minimum is used so the user
// already speaking during calibration does not raise the floor; the
// result is capped so a loud room cannot push the threshold out of reach.
func NoiseFloor(samples []float64) float64 {
	if len(samples) == 0 {
		return 0
	}
	sorted := append([]float64(nil), samples...)
	sort.Float64s(sorted)
	floor := sorted[0]
	if floor < 0 {
		floor = 0
	}
	if floor > 0.01 {
		floor = 0.01
	}
	return floor
}

// SpeechThreshold returns the adaptive (rms, peak) speech line for a
// calibrated noise floor: comfortably above the floor, but always at or
// below the old fixed threshold, and much lower in a quiet room.
func SpeechThreshold(noiseFloor float64) (rms, peak float64) {
	rms = noiseFloor*2.5 + 0.004
	if rms < MinSpeechRMS {
		rms = MinSpeechRMS
	}
	if rms > MaxSpeechRMS {
		rms = MaxSpeechRMS
	}
	peak = rms * 5
	if peak < MinSpeechPeak {
		peak = MinSpeechPeak
	}
	if peak > MaxSpeechPeak {
		peak = MaxSpeechPeak
	}
	return rms, peak
}

// IsSpeech reports whether one level tick counts as speech.
func IsSpeech(rms, peak, noiseFloor float64) bool {
	tr, tp := SpeechThreshold(noiseFloor)
	return rms > tr || peak > tp
}

// Diagnosis codes for a failed/empty listening attempt.
const (
	DiagOK         = "ok"
	DiagNoDevice   = "no_device"  // no microphone found
	DiagPermission = "permission" // browser/OS blocked the mic
	DiagNoSignal   = "no_signal"  // device opened but delivered silence
	DiagTooQuiet   = "too_quiet"  // some signal, never reached speech
	DiagNotHeard   = "not_heard"  // speech seen, transcript empty
)

// Diagnose classifies a listening attempt. errName is the getUserMedia
// DOMException name ("" if the stream opened); maxRMS is the loudest tick
// seen; speechSeen whether the adaptive threshold was ever crossed.
func Diagnose(errName string, maxRMS float64, speechSeen bool) string {
	switch errName {
	case "NotFoundError", "DevicesNotFoundError", "OverconstrainedError":
		return DiagNoDevice
	case "NotAllowedError", "SecurityError", "PermissionDeniedError":
		return DiagPermission
	case "":
		// stream opened; fall through to level diagnosis
	default:
		return DiagPermission
	}
	if speechSeen {
		return DiagNotHeard
	}
	if maxRMS < NoSignalRMS {
		return DiagNoSignal
	}
	return DiagTooQuiet
}

// DiagnoseMessage is the plain Bangla+English explanation + fix for a code.
// Bangla first: that is the language the failure was reported in.
func DiagnoseMessage(code string) (bn, en string) {
	switch code {
	case DiagNoDevice:
		return "কোনো মাইক্রোফোন পাওয়া যায়নি। হেডফোন/মাইক লাগিয়ে আবার চেষ্টা করুন।",
			"No microphone found. Plug in a headset/mic and try again."
	case DiagPermission:
		return "মাইক্রোফোনের অনুমতি বন্ধ আছে। Windows Settings → Privacy → Microphone-এ অনুমতি চালু করুন, তারপর আবার চেষ্টা করুন।",
			"Microphone permission is blocked. Allow it in Windows Settings → Privacy → Microphone, then try again."
	case DiagNoSignal:
		return "মাইক খুলেছে কিন্তু কোনো শব্দ আসছে না। সঠিক মাইক সিলেক্ট করা আছে কিনা আর মাইকের সুইচ/মিউট বন্ধ কিনা দেখুন। Settings-এ Mic test করে দেখুন।",
			"The mic opened but no sound arrived. Check the right mic is selected and not muted/switched off. Try Settings → Mic test."
	case DiagTooQuiet:
		return "শব্দ খুব আস্তে আসছে। মাইকের কাছে এসে একটু জোরে বলুন, বা Windows-এ মাইকের ভলিউম বাড়ান।",
			"Your voice is arriving too quietly. Speak closer/louder, or raise the mic volume in Windows."
	case DiagNotHeard:
		return "শব্দ পেয়েছি কিন্তু কথা বুঝতে পারিনি। আবার পরিষ্কার করে বলুন।",
			"I heard sound but could not make out the words. Please say it again clearly."
	default:
		return "আবার চেষ্টা করুন।", "Please try again."
	}
}

// MicTestResult grades a Settings mic test (3s record): peak/RMS level
// mapped to the same diagnosis codes, "ok" when speech-level signal came in.
func MicTestResult(maxRMS, maxPeak float64) string {
	if IsSpeech(maxRMS, maxPeak, 0) {
		return DiagOK
	}
	if maxRMS < NoSignalRMS {
		return DiagNoSignal
	}
	return DiagTooQuiet
}
