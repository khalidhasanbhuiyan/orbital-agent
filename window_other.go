//go:build !windows && !darwin

package main

import "log"

// Non-Windows: no native window (headless/dev). Backend still serves.
func (a *app) openNativeWindow(url string) windowResult {
	log.Printf("native window unsupported on this OS; UI at %s", url)
	return windowAlreadyOpen
}

func webview2MissingDialog() {}
