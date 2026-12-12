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

func spliceContext(ctx context.Context, left, right io.ReadWriteCloser, add func(int)) {
	stop := context.AfterFunc(ctx, func() {
		_ = left.Close()
		_ = right.Close()
	})
	defer stop()
	splice(left, right, add)
}

func splice(left, right io.ReadWriteCloser, add func(int)) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_ = copyCount(right, left, add)
		_ = right.Close()
	}()
	go func() {
		defer wg.Done()
		_ = copyCount(left, right, add)
		_ = left.Close()
	}()
	wg.Wait()
}

func copyCount(dst io.Writer, src io.Reader, add func(int)) error {
	buf := make([]byte, 32*1024)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if add != nil {
				add(n)
			}
			if _, writeErr := dst.Write(buf[:n]); writeErr != nil {
				return writeErr
			}
		}
		if err != nil {
			return err
		}
	}
}
