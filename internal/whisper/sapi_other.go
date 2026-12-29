//go:build !windows

package whisper

import (
	"context"
	"errors"
)

// sapiTranscribe is Windows-only (offline SAPI recognizer).
func sapiTranscribe(ctx context.Context, wav []byte, lang string) (string, error) {
	return "", errors.New("sapi unavailable on this platform")
}
