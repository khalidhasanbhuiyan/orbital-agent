package system

// NormalizeAbsolute converts physical virtual-desktop coordinates to the
// 0..65535 absolute range SendInput MOUSEEVENTF_ABSOLUTE|VIRTUALDESK
// expects. Pure function so DPI/multi-monitor math is unit-testable.
func NormalizeAbsolute(x, y, originX, originY, width, height int) (int32, int32) {
	if width <= 1 {
		width = 1920
	}
	if height <= 1 {
		height = 1080
	}
	nx := int64(x-originX) * 65535 / int64(width-1)
	ny := int64(y-originY) * 65535 / int64(height-1)
	if nx < 0 {
		nx = 0
	}
	if ny < 0 {
		ny = 0
	}
	if nx > 65535 {
		nx = 65535
	}
	if ny > 65535 {
		ny = 65535
	}
	return int32(nx), int32(ny)
}

// SelfTestResult is the Settings action self-test outcome.
type SelfTestResult struct {
	OK        bool   `json:"ok"`
	Message   string `json:"message"`
	MessageBN string `json:"messageBn"`
	FromX     int    `json:"fromX"`
	FromY     int    `json:"fromY"`
	ToX       int    `json:"toX"`
	ToY       int    `json:"toY"`
}

// ActionSelfTest moves the cursor a little, verifies it really moved,
// clicks the given test-pad point (the Orbital Settings pad), then
// returns the cursor. On non-Windows it reports simulated honestly.
func ActionSelfTest(padX, padY int) SelfTestResult {
	st := GetStats()
	fromX, fromY := st.CursorX, st.CursorY
	ClearAgentCursor()
	move := MoveCursor(fromX+24, fromY)
	if !move.OK {
		return SelfTestResult{OK: false, Message: "Mouse move failed: " + move.Message,
			MessageBN: "মাউস সরানো যায়নি: " + move.MessageBN, FromX: fromX, FromY: fromY}
	}
	click := ClickAtTestPad(padX, padY)
	MoveCursor(fromX, fromY)
	ClearAgentCursor()
	if !click.OK {
		return SelfTestResult{OK: false, Message: "Test click failed: " + click.Message,
			MessageBN: "টেস্ট ক্লিক হয়নি: " + click.MessageBN,
			FromX:     fromX, FromY: fromY, ToX: padX, ToY: padY}
	}
	return SelfTestResult{OK: true,
		Message:   "Action self-test done: mouse moved and test pad clicked.",
		MessageBN: "অ্যাকশন টেস্ট হয়ে গেছে: মাউস সরেছে এবং টেস্ট প্যাডে ক্লিক হয়েছে।",
		FromX:     fromX, FromY: fromY, ToX: padX, ToY: padY}
}
