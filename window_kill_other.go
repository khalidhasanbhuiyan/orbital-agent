//go:build !darwin

package main

// killNativeShell is macOS-only (Swift shell child). Windows/other
// keep their existing window-close behavior unchanged.
func killNativeShell() {}
