//go:build !windows && !darwin

package system

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// OpenBrowser opens a URL in the system browser (OAuth). https only.
func OpenBrowser(rawURL string) {
	if !strings.HasPrefix(rawURL, "https://") {
		return
	}
	if runtime.GOOS == "darwin" {
		_ = exec.Command("open", rawURL).Start()
		return
	}
	if bin, err := exec.LookPath("xdg-open"); err == nil {
		_ = exec.Command(bin, rawURL).Start()
	}
}

// PickFile uses zenity/kdialog when present (dev only; Windows is native).
func PickFile(kind string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if bin, err := exec.LookPath("zenity"); err == nil {
		args := []string{"--file-selection", "--title=Orbital Brain Manager"}
		if kind == "folder" {
			args = append(args, "--directory")
		}
		out, err := exec.CommandContext(ctx, bin, args...).Output()
		if err != nil {
			return "", nil // cancelled
		}
		return strings.TrimSpace(string(out)), nil
	}
	return "", errors.New("no file picker on this system; paste the path instead")
}
