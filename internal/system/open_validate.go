package system

import (
	"fmt"
	"regexp"
	"strings"
)

// Direct-launch validation for the OpenTarget fallback (v7.0 audit
// S2). The old fallback ran `cmd /c start "" <file> <params...>` with
// unescaped caller text: cmd.exe re-parses its command line, so a
// target containing &, |, ^ or %VAR% could smuggle a second command.
// There is no shell fallback anymore. When ShellExecuteW fails, only
// a bare program name resolved on PATH to a real .exe/.com may be
// exec'd directly (no shell, argv passed as argv), and every
// argument must be free of shell metacharacters.

var bareProgramRe = regexp.MustCompile(`(?i)^[a-z0-9][a-z0-9._-]*(\.exe|\.com)?$`)

// ValidateDirectLaunch checks file/params for the no-shell fallback
// and returns the argument list. file must be a bare program name
// (no path, drive, spaces, quotes or metacharacters); params are
// split on whitespace and each token must not contain shell
// metacharacters or quotes.
func ValidateDirectLaunch(file, params string) ([]string, error) {
	if !bareProgramRe.MatchString(file) {
		return nil, fmt.Errorf("refusing direct launch of non-bare program name %q", file)
	}
	args := strings.Fields(params)
	for _, a := range args {
		if strings.ContainsAny(a, "&|<>^%\"'`;$(){}[]\r\n") {
			return nil, fmt.Errorf("refusing direct launch argument %q", a)
		}
	}
	return args, nil
}

// DirectLaunchExtOK: only real executables may be exec'd directly.
// .bat/.cmd shims (e.g. code.cmd) would need cmd.exe to interpret
// them, which is exactly the shell path that was removed.
func DirectLaunchExtOK(path string) bool {
	low := strings.ToLower(path)
	return strings.HasSuffix(low, ".exe") || strings.HasSuffix(low, ".com")
}
