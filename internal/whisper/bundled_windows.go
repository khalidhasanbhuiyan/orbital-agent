//go:build windows

package whisper

import _ "embed"

// Bundled voice engine (v4.9): only the small engine (~9 MB) rides in
// the exe. The model is a separate AppData component, downloaded once
// and preserved across exe updates, so updates stay small.
//
//go:embed assets/whisper-bin-x64.zip
var bundledEngineZip []byte

var bundledModel []byte

const bundledModelID = "base"
