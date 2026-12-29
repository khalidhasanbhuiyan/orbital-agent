//go:build !windows

package system

// ForegroundElements is Windows-only (UI Automation). Off Windows it
// always returns ErrUIAUnsupported so callers fall back to vision
// targeting; Mac behaviour is otherwise unchanged.
func ForegroundElements() ([]UIElement, error) {
	return nil, ErrUIAUnsupported
}

// FocusedIsPassword is Windows-only (UIA IsPassword); off Windows it
// always returns false, so Mac learning behaviour is unchanged.
func FocusedIsPassword() bool { return false }
