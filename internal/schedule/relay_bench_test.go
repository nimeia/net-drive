package schedule

import (
	"bytes"
	"io"
	"testing"
)

// Exercise both forwarding loops of many short relays, excluding socket
// setup, TLS and disk I/O. Each iteration consumes two 64 KiB inputs.
func BenchmarkRelayBuffers(b *testing.B) {
	payload := bytes.Repeat([]byte{0x45}, 64<<10)
	var src bytes.Reader
	forwarded := 0
	count := func(n int) { forwarded += n }
	b.SetBytes(int64(len(payload) * 2))
	b.ReportAllocs()
	for b.Loop() {
		forwarded = 0
		for range 2 {
			src.Reset(payload)
			if copyCount(io.Discard, &src, count) {
				b.Fatal("write failed")
			}
		}
		if forwarded != 2*len(payload) {
			b.Fatalf("forwarded %d bytes", forwarded)
		}
	}
}
