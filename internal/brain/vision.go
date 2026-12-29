package brain

import "strings"

// v7.19 vision loop + CapCut autonomous edit (deterministic hands).
// Loop: screenshot -> act -> screenshot verify, repeat. Relative
// click_at targets are fractions of screen (0..1) so any resolution works.

func step(action, target, label string) PlanStep {
	return PlanStep{Action: action, Target: target, Label: label, LabelBN: label, Status: "pending"}
}

// VisionSteps: browser first website/video, generic click/play.
func VisionSteps(text string) ([]PlanStep, bool) {
	low := strings.ToLower(text)
	if (negatedActionCommand(text) || containsAny(strings.ToLower(text), "koro na", "korba na", "করো না", "don't", "do not")) || (IsQuestionForm(text) && !IsExplicitImperative(text)) {
		return nil, false
	}
	browser := containsAny(low, "browser", "ব্রাউজার", "website", "ওয়েবসাইট", "site")
	video := containsAny(low, "video", "ভিডিও", "play", "চালাও", "chalao")
	first := containsAny(low, "first", "প্রথম", "prothom", "1st")
	if browser && video {
		steps := []PlanStep{step("open", "browser", "Open browser"), step("wait", "2500", "Wait for page")}
		if first {
			steps = append(steps, step("screenshot", "", "See screen"),
				step("click_at", "0.35,0.38", "Open first result"),
				step("wait", "2500", "Wait for video page"),
				step("screenshot", "", "Verify video page"),
				step("click_at", "0.50,0.50", "Play video"),
				step("wait", "1200", "Wait"),
				step("screenshot", "", "Verify playing"))
		} else {
			steps = append(steps, step("screenshot", "", "See screen"),
				step("click_at", "0.50,0.50", "Play video"),
				step("screenshot", "", "Verify playing"))
		}
		return steps, true
	}
	if containsAny(low, "vision loop", "screen dekhe", "স্ক্রিন দেখে", "nije nije click") {
		return []PlanStep{step("screenshot", "", "See screen"), step("wait", "800", "Think"), step("screenshot", "", "Verify")}, true
	}
	return nil, false
}

// CapCutSteps: autonomous professional edit plan executed in CapCut
// with vision checkpoints. Stuck/confused -> reply asks user, who can
// instruct mid-edit (next command continues).
func CapCutSteps(text string) ([]PlanStep, bool) {
	low := strings.ToLower(text)
	if (negatedActionCommand(text) || containsAny(strings.ToLower(text), "koro na", "korba na", "করো না", "don't", "do not")) || (IsQuestionForm(text) && !IsExplicitImperative(text)) {
		return nil, false
	}
	if !containsAny(low, "capcut", "ক্যাপকাট") {
		return nil, false
	}
	if !containsAny(low, "edit", "এডিট", "video", "ভিডিও", "raw", "professional", "প্রফেশনাল", "trim", "caption", "export") {
		return nil, false
	}
	steps := []PlanStep{
		step("open", "capcut", "Open CapCut"),
		step("wait", "4000", "Wait for CapCut"),
		step("screenshot", "", "See CapCut"),
		{Action: "reply", Text: "CapCut edit plan: 1) bad footage trim, 2) hook first 3s, 3) cuts on beat, 4) captions, 5) music low under voice, 6) transitions only where scene changes, 7) color/brightness fix, 8) export 1080p. Majhe atke gele instruction dio, sei onujayi korbo. / I will edit step by step and ask if stuck.", Label: "Edit plan", LabelBN: "Edit plan", Status: "pending"},
		step("hotkey", "ctrl+i", "Import media"),
		step("wait", "1500", "Wait import"),
		step("screenshot", "", "Verify import"),
		step("hotkey", "ctrl+b", "Split at playhead"),
		step("screenshot", "", "Verify timeline"),
		step("hotkey", "ctrl+s", "Save project"),
		step("screenshot", "", "Verify saved"),
	}
	return steps, true
}

// ActionSteps is the shared deterministic fallback for ALL brains.
func ActionSteps(text string) ([]PlanStep, bool) {
	if s, ok := CapCutSteps(text); ok {
		return s, true
	}
	return VisionSteps(text)
}
