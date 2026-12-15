package schedule

import (
	"bufio"
	"context"
	"io"
	"net"
	"sync"
)

// prefixConn replays bytes that bufio already pulled past a control line
// so the following raw splice does not drop or recount them.
type prefixConn struct {
	net.Conn
	reader *bufio.Reader
}

func (p prefixConn) Read(b []byte) (int, error) {
	if p.reader != nil && p.reader.Buffered() > 0 {
		return p.reader.Read(b)
	}
	return p.Conn.Read(b)
}

// Record which side failed before closing either socket. The mount can
// immediately reconnect as soon as its local socket receives EOF.
func spliceContext(ctx context.Context, left, right io.ReadWriteCloser, upload, download func(int), onRightFailure func()) {
	var once sync.Once
	finish := func(rightFailed bool) {
		once.Do(func() {
			if rightFailed && onRightFailure != nil {
				onRightFailure()
			}
			_ = left.Close()
			_ = right.Close()
		})
	}
	stop := context.AfterFunc(ctx, func() { finish(false) })
	defer stop()
	var wg sync.WaitGroup
	wg.Go(func() { finish(copyCount(right, left, upload)) })
	finish(!copyCount(left, right, download))
	wg.Wait()
}

const relayBufferSize = 32 << 10

var copyBuffers = sync.Pool{New: func() any { return new([relayBufferSize]byte) }}

func copyCount(dst io.Writer, src io.Reader, add func(int)) (writeFailed bool) {
	var buf []byte
	if _, udp := dst.(*udpStream); udp {
		// Write waits for its last ACK. Let a large read fill the whole
		// congestion window instead of draining it after every 32 KiB.
		buf = make([]byte, udpMaxWindow*udpPayload)
	} else {
		block := copyBuffers.Get().(*[relayBufferSize]byte)
		buf = block[:]
		defer func() {
			clear(block[:])
			copyBuffers.Put(block)
		}()
	}
	for {
		n, err := src.Read(buf)
		if n > 0 {
			written, writeErr := dst.Write(buf[:n])
			if add != nil {
				add(written)
			}
			if writeErr != nil || written != n {
				return true
			}
		}
		if err != nil {
			return false
		}
	}
}
