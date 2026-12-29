package system

import "testing"

// v7.0 audit S2: no cmd.exe fallback; direct launch only for a bare
// program name with metachar-free arguments.
func TestV70ValidateDirectLaunch(t *testing.T) {
	for _, tc := range []struct{ file, params string }{
		{"code", ""},
		{"notepad.exe", "notes.txt"},
		{"mstsc.exe", "/v:pc1"},
	} {
		if _, err := ValidateDirectLaunch(tc.file, tc.params); err != nil {
			t.Errorf("ValidateDirectLaunch(%q,%q): %v", tc.file, tc.params, err)
		}
	}
	for _, tc := range []struct{ file, params string }{
		{"x&calc.exe", ""},         // cmd separator smuggling
		{"calc.exe&evil", ""},      //
		{`C:\temp\evil.exe`, ""},   // path, not bare name
		{"evil.exe", "& calc.exe"}, // metachar argument
		{"evil.exe", "%PATH%"},     // env expansion
		{"evil.exe", `"quoted"`},   // quote smuggling
		{"evil|calc", ""},          //
		{"", ""},                   //
		{"a b.exe", ""},            // space in name
		{"evil.exe", "x|y"},        //
		{"evil.exe", "$(calc)"},    //
	} {
		if _, err := ValidateDirectLaunch(tc.file, tc.params); err == nil {
			t.Errorf("ValidateDirectLaunch(%q,%q) must refuse", tc.file, tc.params)
		}
	}
	if !DirectLaunchExtOK(`C:\Windows\notepad.exe`) || DirectLaunchExtOK(`C:\x\code.cmd`) ||
		DirectLaunchExtOK(`C:\x\run.bat`) {
		t.Error("only .exe/.com may launch directly")
	}
}
