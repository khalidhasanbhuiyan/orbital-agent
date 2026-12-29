//go:build !windows

package whisper

// Non-Windows builds (dev/CI) carry no bundled assets; tests inject
// bundledEngineZip directly. The model is never bundled.
var bundledEngineZip []byte
var bundledModel []byte

const bundledModelID = "base"
