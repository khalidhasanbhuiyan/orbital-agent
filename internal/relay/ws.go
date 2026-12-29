// Package relay: Orbital outbound WSS relay client + deployable relay
// server. Orbital dials OUT to a stable
// relay URL; Muse POSTs MCP JSON-RPC to the relay; relay forwards over
// the WebSocket; Orbital executes locally and replies. No inbound
// tunnel, no quick-tunnel 429, no SSH provider roulette.
// Minimal RFC6455 text+binary frame implementation, stdlib only.
// WriteBinary/ReadMessage, fragmented-message reassembly with a
// total cap, ping answered with pong (pong consumed), control frames
// may interleave inside a fragmented message.
package relay

import (
	"bufio"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

// WebSocket opcodes (RFC6455 §5.2).
const (
	opContinuation byte = 0
	opText         byte = 1
	opBinary       byte = 2
	opClose        byte = 8
	opPing         byte = 9
	opPong         byte = 10
)

// maxWSMessage caps one reassembled message (and any single frame).
// Observe-size payloads are tens of KB; 8 MiB leaves ample headroom
// while a hostile/broken peer cannot force unbounded allocation:
// fragments are rejected as soon as the running total exceeds it.
const maxWSMessage = 8 << 20

type wsConn struct {
	c      net.Conn
	r      *bufio.Reader
	mu     sync.Mutex
	client bool // mask outgoing frames
}

func wsAcceptKey(key string) string {
	h := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	return base64.StdEncoding.EncodeToString(h[:])
}

func (w *wsConn) writeFrame(op byte, payload []byte) error {
	return w.writeFrameFin(op, payload, true)
}

// writeFrameFin writes one frame; fin=false starts/continues a
// fragmented message (data op first, opContinuation after).
func (w *wsConn) writeFrameFin(op byte, payload []byte, fin bool) error {
	_ = w.c.SetWriteDeadline(time.Now().Add(15 * time.Second))
	w.mu.Lock()
	defer w.mu.Unlock()
	var hdr []byte
	b0 := op
	if fin {
		b0 |= 0x80
	}
	n := len(payload)
	maskBit := byte(0)
	if w.client {
		maskBit = 0x80
	}
	switch {
	case n < 126:
		hdr = []byte{b0, maskBit | byte(n)}
	case n < 65536:
		hdr = []byte{b0, maskBit | 126, byte(n >> 8), byte(n)}
	default:
		hdr = make([]byte, 10)
		hdr[0], hdr[1] = b0, maskBit|127
		binary.BigEndian.PutUint64(hdr[2:], uint64(n))
	}
	data := payload
	if w.client {
		var mask [4]byte
		if _, err := rand.Read(mask[:]); err != nil {
			return err
		}
		hdr = append(hdr, mask[:]...)
		data = make([]byte, n)
		for i := range payload {
			data[i] = payload[i] ^ mask[i%4]
		}
	}
	if _, err := w.c.Write(hdr); err != nil {
		return err
	}
	_, err := w.c.Write(data)
	return err
}

func (w *wsConn) WriteText(b []byte) error   { return w.writeFrame(opText, b) }
func (w *wsConn) WriteBinary(b []byte) error { return w.writeFrame(opBinary, b) }
func (w *wsConn) WritePing(b []byte) error   { return w.writeFrame(opPing, b) }
func (w *wsConn) WritePong(b []byte) error   { return w.writeFrame(opPong, b) }
func (w *wsConn) Close() error {
	// A blocked close-frame write must never hang Stop/reconnect:
	// bound it, then close the socket regardless.
	_ = w.c.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_ = w.writeFrame(opClose, nil)
	return w.c.Close()
}

// ReadMessage returns the next complete data message: opcode
// (opText or opBinary) and the reassembled payload. Fragmented
// messages (FIN=0 data frame + continuation frames) are joined,
// with the running total capped at maxWSMessage. Ping is answered
// with pong carrying the same payload and pong is consumed, even
// when either interleaves inside a fragmented message. A close
// frame returns (opClose, payload, io.EOF).
func (w *wsConn) ReadMessage() (byte, []byte, error) {
	var msg []byte
	var msgOp byte
	fragmented := false
	for {
		_ = w.c.SetReadDeadline(time.Now().Add(90 * time.Second))
		h := make([]byte, 2)
		if _, err := io.ReadFull(w.r, h); err != nil {
			return 0, nil, err
		}
		if h[0]&0x70 != 0 {
			return 0, nil, errors.New("websocket: RSV bits set")
		}
		fin, op := h[0]&0x80 != 0, h[0]&0x0f
		masked, n := h[1]&0x80 != 0, int64(h[1]&0x7f)
		if n == 126 {
			b := make([]byte, 2)
			if _, err := io.ReadFull(w.r, b); err != nil {
				return 0, nil, err
			}
			n = int64(binary.BigEndian.Uint16(b))
		} else if n == 127 {
			b := make([]byte, 8)
			if _, err := io.ReadFull(w.r, b); err != nil {
				return 0, nil, err
			}
			n = int64(binary.BigEndian.Uint64(b))
		}
		if n < 0 || n > maxWSMessage {
			return 0, nil, errors.New("websocket: frame too large")
		}
		if op >= opClose && (!fin || n > 125) {
			return 0, nil, errors.New("websocket: invalid control frame")
		}
		var mask [4]byte
		if masked {
			if _, err := io.ReadFull(w.r, mask[:]); err != nil {
				return 0, nil, err
			}
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(w.r, payload); err != nil {
			return 0, nil, err
		}
		if masked {
			for i := range payload {
				payload[i] ^= mask[i%4]
			}
		}
		switch op {
		case opPing:
			_ = w.writeFrame(opPong, payload)
			continue
		case opPong:
			continue
		case opClose:
			return opClose, payload, io.EOF
		case opText, opBinary:
			if fragmented {
				return 0, nil, errors.New("websocket: data frame inside fragmented message")
			}
			if fin {
				return op, payload, nil
			}
			fragmented, msgOp = true, op
			msg = append(msg[:0], payload...)
		case opContinuation:
			if !fragmented {
				return 0, nil, errors.New("websocket: continuation without start")
			}
			if int64(len(msg))+n > maxWSMessage {
				return 0, nil, errors.New("websocket: message too large")
			}
			msg = append(msg, payload...)
			if fin {
				return msgOp, msg, nil
			}
		default:
			return 0, nil, fmt.Errorf("websocket: unknown opcode %d", op)
		}
	}
}

// ReadText returns the next complete message payload, answering
// pings. Kept for compatibility: as before, a binary message's
// payload is returned too (envelope JSON may arrive either way);
// use ReadMessage when the opcode matters.
func (w *wsConn) ReadText() ([]byte, error) {
	_, payload, err := w.ReadMessage()
	if err != nil {
		return nil, err
	}
	return payload, nil
}

func dialWS(rawURL, room, secret string) (*wsConn, error) {
	// rawURL https://host or http://host (tests)
	scheme, rest := "https", rawURL
	if strings.HasPrefix(rawURL, "http://") {
		scheme, rest = "http", strings.TrimPrefix(rawURL, "http://")
	} else {
		rest = strings.TrimPrefix(rawURL, "https://")
	}
	host := strings.SplitN(rest, "/", 2)[0]
	addr := host
	if !strings.Contains(host, ":") {
		if scheme == "https" {
			addr += ":443"
		} else {
			addr += ":80"
		}
	}
	var conn net.Conn
	var err error
	if scheme == "https" {
		conn, err = tlsDial(addr, strings.Split(host, ":")[0])
	} else {
		conn, err = net.DialTimeout("tcp", addr, dialTimeout)
	}
	if err != nil {
		return nil, err
	}
	keyB := make([]byte, 16)
	_, _ = rand.Read(keyB)
	key := base64.StdEncoding.EncodeToString(keyB)
	req := fmt.Sprintf("GET /orbital?room=%s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\nX-Orbital-Room: %s\r\nX-Orbital-Relay-Secret: %s\r\n\r\n", room, host, key, room, secret)
	if _, err := conn.Write([]byte(req)); err != nil {
		conn.Close()
		return nil, err
	}
	_ = conn.SetReadDeadline(time.Now().Add(dialTimeout))
	br := bufio.NewReader(conn)
	status, err := br.ReadString('\n')
	if err != nil || !strings.HasPrefix(status, "HTTP/1.1 101") {
		conn.Close()
		return nil, fmt.Errorf("relay handshake: %s %v", strings.TrimSpace(status), err)
	}
	acceptOK := false
	for i := 0; i < 64; i++ { // bounded header count/size
		line, err := br.ReadString('\n')
		if err != nil || len(line) > 8192 {
			conn.Close()
			return nil, fmt.Errorf("relay handshake headers: %v", err)
		}
		if line == "\r\n" {
			break
		}
		if strings.HasPrefix(strings.ToLower(line), "sec-websocket-accept:") &&
			strings.TrimSpace(line[strings.Index(line, ":")+1:]) == wsAcceptKey(key) {
			acceptOK = true
		}
		if i == 63 {
			conn.Close()
			return nil, fmt.Errorf("relay handshake: too many headers")
		}
	}
	if !acceptOK {
		conn.Close()
		return nil, fmt.Errorf("relay handshake: bad Sec-WebSocket-Accept")
	}
	_ = conn.SetReadDeadline(time.Time{})
	return &wsConn{c: conn, r: br, client: true}, nil
}
