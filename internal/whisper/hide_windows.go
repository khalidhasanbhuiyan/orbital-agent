//go:build windows

package whisper

import "golang.org/x/sys/windows"

// hideFolder sets FILE_ATTRIBUTE_HIDDEN so the voice component folder
// in AppData is not accidentally deleted from Explorer.
func hideFolder(path string) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		return
	}
	_ = windows.SetFileAttributes(p, attrs|windows.FILE_ATTRIBUTE_HIDDEN)
}
