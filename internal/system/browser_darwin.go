//go:build darwin

package system

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

func OpenBrowser(rawURL string) {
	if !strings.HasPrefix(rawURL, "https://") {
		return
	}
	_ = exec.Command("open", rawURL).Start()
}

func PickFile(kind string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	script := `POSIX path of (choose file with prompt "Orbital: choose a file")`
	if kind == "folder" {
		script = `POSIX path of (choose folder with prompt "Orbital: choose a folder")`
	}
	out, err := exec.CommandContext(ctx, "osascript", "-e", script).Output()
	if err != nil {
		return "", nil // cancelled
	}
	return strings.TrimSpace(string(out)), nil
}
