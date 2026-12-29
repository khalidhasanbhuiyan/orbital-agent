//go:build windows

package main

// v4 native window: our own Win32 HWND (created by go-webview2, MIT,
// pure Go, no CGo) hosting WebView2 Evergreen. This replaces the Edge
// --app launch + FindWindow/restyle ladder that repeatedly produced a
// tiny strip / white fullscreen on the user's laptop: we create the
// window at exact size, style our own HWND, and verify — no hunting
// for another process's window, no browser profile collisions.

import (
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"

	webview2 "github.com/jchv/go-webview2"

	"orbital-agent/internal/config"
	"orbital-agent/internal/system"
	"orbital-agent/internal/ui"
)

var nativeWindowOpen atomic.Bool

// openNativeWindow creates the WebView2 window and blocks pumping its
// message loop until closed. Returns false if the WebView2 runtime is
// missing/unusable (caller shows Bangla dialog + download link).
func (a *app) openNativeWindow(url string) windowResult {
	if !nativeWindowOpen.CompareAndSwap(false, true) {
		// Already open: just re-show/resize the pill.
		_ = a.uiMgr.ShowPill() // keep current mode (big stays big)
		return windowAlreadyOpen
	}
	defer nativeWindowOpen.Store(false)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// v6.3 RAM: user Task Manager idle 327MB (WebView2 164 + GPU 88 +
	// Manager 36 + utilities). Orbital is a tiny pill UI: no GPU
	// process needed (orb is small canvas, CPU raster fine), one
	// renderer, tiny caches, no background services. Mic
	// (getUserMedia) and UI are unaffected by these flags.
	// Note: go-webview2 exposes no TrySuspend/Resume/controller API,
	// and destroy/recreate would kill the in-page wake/voice loop,
	// so hidden low-memory is JS-side: polls 30s, animation static,
	// live frame dropped, chat DOM capped at 30. disable-gpu trades
	// the ~88MB GPU process for small CPU raster of the tiny pill;
	// A/B on the laptop if CPU rises.
	if os.Getenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS") == "" {
		_ = os.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS",
			"--disable-gpu --disable-gpu-compositing "+
				"--disable-extensions --disable-background-networking --disable-sync "+
				"--disable-default-apps --disable-component-update --disable-domain-reliability "+
				"--disable-breakpad --disable-crash-reporter --metrics-recording-only "+
				"--renderer-process-limit=1 --process-per-site "+
				"--disk-cache-size=1048576 --media-cache-size=1048576 "+
				"--js-flags=--max-old-space-size=64")
	}
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		Debug:     false,
		AutoFocus: true,
		DataPath:  filepath.Join(config.ConfigDir(), "webview2-data"),
		WindowOptions: webview2.WindowOptions{
			Title:  "Orbital",
			Width:  uint(ui.BigLogicalW),
			Height: uint(ui.BigLogicalH),
			Center: true,
		},
	})
	if w == nil {
		log.Printf("webview2: runtime unavailable (NewWithOptions nil)")
		return windowFailed
	}
	hwnd := uintptr(w.Window())
	if err := a.uiMgr.AdoptNativeWindow(hwnd); err != nil {
		log.Printf("webview2: adopt native window: %v (continuing, window is ours and sized)", err)
	} else {
		log.Printf("webview2: native window adopted+verified hwnd=%x", hwnd)
	}
	// Accelerators off (F5/Ctrl+R/F12/devtools): go-webview2 exposes no
	// Settings API, so block at JS level before any page script runs.
	w.Init(`document.addEventListener('keydown',function(e){
	  var k=(e.key||'').toLowerCase();
	  if(k==='f5'||k==='f12'||((e.ctrlKey||e.metaKey)&&k==='r')||
	     ((e.ctrlKey||e.metaKey)&&e.shiftKey&&['i','j','c'].includes(k))){e.preventDefault();e.stopPropagation();}
	},true);`)
	a.setReloadWin(func() { w.Dispatch(func() { w.Navigate(url) }) })
	defer a.setReloadWin(nil)
	w.Navigate(url)
	w.Run() // blocks until window closed
	log.Printf("webview2: window closed")
	return windowClosed
}

func webview2MissingDialog() {
	showDialog("Orbital could not open",
		"The Microsoft WebView2 Runtime was not found.\n"+
			"It is part of Windows and is usually already installed.\n"+
			"Press OK to open the Microsoft download page, install the Evergreen Runtime, then open Orbital again.",
		"Orbital খুলতে পারেনি",
		"Microsoft WebView2 রানটাইম পাওয়া যায়নি।\n"+
			"এটা উইন্ডোজের নিজের অংশ, সাধারণত আগে থেকেই থাকে।\n"+
			"ঠিক আছে চাপলে Microsoft-এর ডাউনলোড পেজ খুলবে — Evergreen রানটাইম ইনস্টল করে Orbital আবার খুলুন।")
	system.OpenBrowser("https://developer.microsoft.com/en-us/microsoft-edge/webview2/")
}
