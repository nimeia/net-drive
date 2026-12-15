package transport

import (
	"io"
	"net"
	"sync"

	"developer-mount/internal/protocol"
)

const (
	inlineDataLimit = 32 << 10
	firstBlockSize  = 16 << 10 // one full-sized TLS plaintext record
)

// PreparedFrame keeps large binary data separate from its wire prefix.
// The caller must leave the payload unchanged until Send returns.
type PreparedFrame struct {
	prefix []byte
	data   []byte
}

// PrepareFrame validates and encodes before changing any connection deadlines.
// JSON, control messages and small binary frames retain a single buffer.
func PrepareFrame(header protocol.Header, payload any) (PreparedFrame, error) {
	if header.Flags&protocol.FlagBinary != 0 {
		return encodeBinaryFrame(header, payload, true)
	}
	buf, err := EncodeFrame(header, payload)
	return PreparedFrame{prefix: buf}, err
}

var firstBlocks = sync.Pool{New: func() any { return new([firstBlockSize]byte) }}

// Send writes exactly one frame. The caller serializes sends and handles
// connection errors. No part of a failed send can safely be replayed.
func (f PreparedFrame) Send(w io.Writer) error {
	if len(f.data) == 0 {
		return writeFull(w, f.prefix)
	}
	// Only use scatter/gather on a raw TCP socket. In particular, never
	// unwrap a TLS connection or bypass an instrumented writer.
	if tcp, ok := w.(*net.TCPConn); ok {
		parts := net.Buffers{f.prefix, f.data}
		// WriteTo consumes exactly the bytes accepted by the socket, so
		// a positive short write can continue at the unconsumed suffix.
		for len(parts) > 0 {
			n, err := parts.WriteTo(tcp)
			if err != nil {
				return err
			}
			if n <= 0 {
				return io.ErrShortWrite
			}
		}
		return nil
	}
	// A standalone prefix can cause a tiny TLS record and an extra round
	// trip in the UDP forwarder. Fill the first write, then lend the rest
	// of the original slice directly to the writer.
	block := firstBlocks.Get().(*[firstBlockSize]byte)
	n := copy(block[:], f.prefix)
	k := copy(block[n:], f.data)
	err := writeFull(w, block[:n+k])
	clear(block[:])
	firstBlocks.Put(block)
	if err != nil {
		return err
	}
	return writeFull(w, f.data[k:])
}

func writeFull(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n <= 0 || n > len(data) {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}
