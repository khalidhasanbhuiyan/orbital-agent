package llm

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
	"strings"
)

// GGUF header metadata (subset): name/architecture/quant/context and
// whether a vision projector is expected. Parsing is bounded: a
// hostile .gguf cannot make Orbital allocate unbounded memory.
type ggufMeta struct {
	Name         string
	Architecture string
	Quant        string
	ContextLen   uint64
	Params       string
	Vision       bool
}

const (
	maxGGUFKeys   = 512
	maxGGUFString = 1 << 20
	maxGGUFArray  = 1 << 20
)

type ggufReader struct {
	r   *bufio.Reader
	err error
}

func (g *ggufReader) u32() uint32 {
	var b [4]byte
	if _, err := io.ReadFull(g.r, b[:]); err != nil {
		g.err = err
		return 0
	}
	return binary.LittleEndian.Uint32(b[:])
}
func (g *ggufReader) u64() uint64 {
	var b [8]byte
	if _, err := io.ReadFull(g.r, b[:]); err != nil {
		g.err = err
		return 0
	}
	return binary.LittleEndian.Uint64(b[:])
}
func (g *ggufReader) str() string {
	n := g.u64()
	if g.err != nil {
		return ""
	}
	if n > maxGGUFString {
		g.err = errors.New("gguf string too large")
		return ""
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(g.r, b); err != nil {
		g.err = err
		return ""
	}
	return string(b)
}
func (g *ggufReader) skip(n uint64) {
	if _, err := io.CopyN(io.Discard, g.r, int64(n)); err != nil {
		g.err = err
	}
}

// value reads one metadata value of GGUF type t; returns string form
// for string/int values, "" otherwise. Depth-bounded for arrays.
func (g *ggufReader) value(t uint32, depth int) string {
	if depth > 4 {
		g.err = errors.New("gguf nesting too deep")
		return ""
	}
	switch t {
	case 0, 1, 7: // uint8 int8 bool
		g.skip(1)
	case 2, 3: // uint16 int16
		g.skip(2)
	case 4: // uint32
		return itoa(uint64(g.u32()))
	case 5: // int32
		return itoa(uint64(uint32(g.u32())))
	case 6: // float32
		g.skip(4)
	case 10: // uint64
		return itoa(g.u64())
	case 11: // int64
		return itoa(g.u64())
	case 12: // float64
		g.skip(8)
	case 8: // string
		return g.str()
	case 9: // array
		et := g.u32()
		n := g.u64()
		if n > maxGGUFArray {
			g.err = errors.New("gguf array too large")
			return ""
		}
		for i := uint64(0); i < n && g.err == nil; i++ {
			g.value(et, depth+1)
		}
	default:
		g.err = errors.New("unknown gguf value type")
	}
	return ""
}

func itoa(v uint64) string {
	if v == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for v > 0 {
		i--
		b[i] = byte('0' + v%10)
		v /= 10
	}
	return string(b[i:])
}

func parseGGUF(path string) (ggufMeta, error) {
	f, err := os.Open(path)
	if err != nil {
		return ggufMeta{}, err
	}
	defer f.Close()
	g := &ggufReader{r: bufio.NewReaderSize(f, 64<<10)}
	var magic [4]byte
	if _, err := io.ReadFull(g.r, magic[:]); err != nil || string(magic[:]) != "GGUF" {
		return ggufMeta{}, errors.New("not a GGUF model file")
	}
	version := g.u32()
	if version < 2 || version > 3 {
		return ggufMeta{}, errors.New("unsupported GGUF version")
	}
	_ = g.u64() // tensor count
	kv := g.u64()
	if kv > maxGGUFKeys {
		return ggufMeta{}, errors.New("gguf metadata too large")
	}
	var m ggufMeta
	for i := uint64(0); i < kv && g.err == nil; i++ {
		key := g.str()
		t := g.u32()
		val := g.value(t, 0)
		switch key {
		case "general.name":
			m.Name = strings.TrimSpace(val)
		case "general.architecture":
			m.Architecture = val
		case "general.quantization_version":
		case "general.size_label":
			m.Params = val
		case "general.file_type":
			m.Quant = fileTypeName(val)
		default:
			if strings.HasSuffix(key, ".context_length") {
				var n uint64
				for _, c := range val {
					if c >= '0' && c <= '9' {
						n = n*10 + uint64(c-'0')
					}
				}
				m.ContextLen = n
			}
			if strings.Contains(key, "vision") || strings.HasPrefix(key, "clip.") {
				m.Vision = true
			}
		}
	}
	if g.err != nil {
		return ggufMeta{}, g.err
	}
	if m.Architecture == "clip" {
		m.Vision = true
	}
	return m, nil
}

func fileTypeName(v string) string {
	// llama.cpp ftype enum (common values only).
	switch v {
	case "0":
		return "F32"
	case "1":
		return "F16"
	case "2":
		return "Q4_0"
	case "3":
		return "Q4_1"
	case "7":
		return "Q8_0"
	case "15":
		return "Q4_K_M"
	case "17":
		return "Q5_K_M"
	case "18":
		return "Q6_K"
	case "30":
		return "IQ4_XS"
	}
	return ""
}

var _ = math.MaxInt
