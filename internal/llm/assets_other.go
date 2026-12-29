//go:build !windows

package llm

// Non-Windows builds use ORBITAL_LLAMA_SERVER / PATH (dev + tests);
// the shipped Windows exe embeds the engine.
var embeddedEngineZip []byte
