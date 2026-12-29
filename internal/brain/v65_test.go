package brain

import (
	"strings"
	"testing"
)

// v6.5 photo bug: "open private window in browser" / "open browser"
// -> ms-settings:defaultapps. Action intent must beat settings.
func TestV65BrowserRouting(t *testing.T) {
	cases := []struct{ in, target string }{
		{"open private window in browser", "browser-private"},
		{"open browser", "browser"},
		{"open the browser", "browser"},
		{"browser kholo", "browser"},
		{"browsr kholo", "browser"},
		{"ব্রাউজার খোলো", "browser"},
		{"private window kholo browser e", "browser-private"},
		{"open incognito window", "browser-private"},
		{"chrome incognito kholo", "chrome-private"},
		{"open private window in chrome", "chrome-private"},
		{"edge inprivate window open koro", "edge-private"},
		{"প্রাইভেট উইন্ডো খোলো", "browser-private"},
		{"can you open browser?", "browser"},
		{"set default browser", "ms-settings:defaultapps"},
		{"default browser bodlao", "ms-settings:defaultapps"},
		{"ডিফল্ট ব্রাউজার বদলাও", "ms-settings:defaultapps"},
		{"open default apps settings", "ms-settings:defaultapps"},
	}
	for _, c := range cases {
		st, ok := BrowserCommandStep(c.in)
		if !ok || st.Target != c.target {
			t.Errorf("BrowserCommandStep(%q) = %+v ok=%v want target %q", c.in, st, ok, c.target)
		}
		steps, ask := DefaultBrainPlan(c.in)
		if len(steps) != 1 || steps[0].Target != c.target {
			t.Errorf("DefaultBrainPlan(%q) = %+v ask=%q want target %q", c.in, steps, ask, c.target)
		}
		plan := Plan(c.in)
		if len(plan) != 1 || plan[0].Target != c.target {
			t.Errorf("Plan(%q) = %+v want target %q", c.in, plan, c.target)
		}
	}
	// Never defaultapps without explicit default-change intent.
	for _, in := range []string{"open browser", "open private window in browser", "browser kholo", "chrome kholo"} {
		if e, ok := deepMatch(in); ok && strings.Contains(e.Target, "defaultapps") {
			t.Errorf("deepMatch(%q) = %q, must not be defaultapps", in, e.Target)
		}
	}
	// Question/negation never opens.
	for _, in := range []string{"what is a private window?", "don't open browser", "browser khulo na"} {
		if st, ok := BrowserCommandStep(in); ok {
			t.Errorf("BrowserCommandStep(%q) = %+v, want no step", in, st)
		}
	}
	// Full Process path (Orbital brain): reply must not claim defaultapps.
	e := New()
	resp := e.Process("open browser", ProcessOptions{Language: "en"})
	if strings.Contains(resp.Reply, "defaultapps") {
		t.Fatalf("Process open browser reply %q", resp.Reply)
	}
	resp = e.Process("open private window in browser", ProcessOptions{Language: "en"})
	if strings.Contains(resp.Reply, "defaultapps") || !strings.Contains(strings.ToLower(resp.Reply), "private") {
		t.Fatalf("Process private reply %q", resp.Reply)
	}
}
