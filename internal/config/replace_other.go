//go:build !windows

package config

import "os"

func replaceFile(tmp, dest string) error { return os.Rename(tmp, dest) }
