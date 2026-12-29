package muse

// FileChunk is one piece of a file the connected agent sends back
// into Orbital chat (a generated song, image, video or document).
// 256 KB raw per call keeps each request well under the bridge
// body limit; the app assembles and hash-verifies before showing.
type FileChunk struct {
	Name      string
	Size      int64
	SHA256    string
	Part      int
	Parts     int
	Data      []byte
	Caption   string
	CommandID string
}
