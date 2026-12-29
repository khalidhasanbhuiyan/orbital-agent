//go:build windows

package llm

import _ "embed"

// Embedded llama.cpp CPU engine (b13360, trimmed server+dlls,
// ~20 MB). Models are NOT embedded: they download once into
// %LocalAppData%\Orbital\models and survive updates.
//
//go:embed assets/llama-win-cpu.zip
var embeddedEngineZip []byte
