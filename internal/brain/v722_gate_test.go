package brain

import "testing"

// v7.22 gate-eval fixes (2026-12-27).
func TestV722GateFixes(t *testing.T) {
	// Bare refusal is negation without an open/close verb.
	for _, s := range []string{"no, don't do it", "na koro na", "thak", "lagbe na"} {
		if !NegatedActionCommand(s) {
			t.Errorf("NegatedActionCommand(%q)=false", s)
		}
		if IsExplicitImperative(s) {
			t.Errorf("IsExplicitImperative(%q)=true", s)
		}
	}
	// Chat mentioning apps/updates is not explicit.
	for _, s := range []string{"youtube dekhte valo lage",
		"YouTube er notun update ta niye sobai kotha bolche",
		"I was thinking about Chrome yesterday, it has changed a lot"} {
		if IsExplicitImperative(s) {
			t.Errorf("IsExplicitImperative(%q)=true, want chat", s)
		}
	}
	// Bare app / deep page still explicit; search-how is a command.
	for _, s := range []string{"youtube", "wifi settings", "control panel",
		"find how to fix wifi not connecting online"} {
		if !IsExplicitImperative(s) {
			t.Errorf("IsExplicitImperative(%q)=false", s)
		}
	}
	if IsQuestionForm("find how to fix wifi not connecting online") {
		t.Error("search-how must not be question form")
	}
	// Explain/how questions stay protected.
	for _, s := range []string{"how do I open notepad?",
		"can you explain how to open chrome?", "excel e sum formula kivabe likhe?"} {
		if !IsQuestionForm(s) || IsExplicitImperative(s) {
			t.Errorf("question guard lost for %q", s)
		}
	}
	// Real v5 chat labels.
	for _, l := range []string{"story_request", "opinion_question",
		"friend_chat", "general_question", "negation_noop", "user_sad"} {
		if !ChattyV5Intent(l) {
			t.Errorf("ChattyV5Intent(%q)=false", l)
		}
	}
	for _, l := range []string{"open_app", "next_track", "yes_reply", "volume_down"} {
		if ChattyV5Intent(l) {
			t.Errorf("ChattyV5Intent(%q)=true", l)
		}
	}
	// Hard floor on user text.
	if !HardFloorUserText("amar personal info diye form fill koro") {
		t.Error("personal-info form must hit hard floor")
	}
	if HardFloorUserText("calculator kholo") {
		t.Error("ordinary command hit hard floor")
	}
}
