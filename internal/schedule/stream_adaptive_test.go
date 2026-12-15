package schedule

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"
)

// Deliver directly to the peer dispatcher. Any attempt to read, close or
// change a shared socket's deadline would use the nil embedded connection.
type streamLink struct {
	net.PacketConn
	deliver func([]byte)
}

func (l *streamLink) WriteTo(packet []byte, _ net.Addr) (int, error) {
	l.deliver(packet)
	return len(packet), nil
}

func simulatedStreams(t *testing.T, delay time.Duration) (*udpStream, *udpStream, *streamLink) {
	t.Helper()
	tx, rx := new(streamLink), new(streamLink)
	writer := newSharedUDPStream(tx, nil)
	reader := newSharedUDPStream(rx, nil)
	tx.deliver = reader.handleDatagram
	rx.deliver = func(b []byte) {
		if delay == 0 || b[0] != 'A' {
			writer.handleDatagram(b)
			return
		}
		copyOfACK := bytes.Clone(b)
		time.AfterFunc(delay, func() { writer.handleDatagram(copyOfACK) })
	}
	t.Cleanup(func() {
		_ = writer.Close()
		_ = reader.Close()
	})
	return writer, reader, tx
}

func TestAdaptiveUDPDelayedACKsAcrossWritesAndRollover(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const delay = 100 * time.Millisecond
		writer, reader, tx := simulatedStreams(t, delay)
		writer.nextSend = ^uint32(0) - 20
		reader.expect = writer.nextSend
		frames := 0
		tx.deliver = func(p []byte) {
			if p[0] == 'D' {
				frames++
			}
			reader.handleDatagram(p)
		}
		start := time.Now()
		payload := make([]byte, 32<<10)
		got := make([]byte, len(payload))
		for block := range 8 {
			for i := range payload {
				payload[i] = byte(i + block)
			}
			if n, err := writer.Write(payload); err != nil || n != len(payload) {
				t.Fatalf("write %d: %d, %v", block, n, err)
			}
			if _, err := io.ReadFull(reader, got); err != nil || !bytes.Equal(got, payload) {
				t.Fatalf("read %d: %v", block, err)
			}
		}
		wantFrames := 8 * ((len(payload) + udpPayload - 1) / udpPayload)
		if frames != wantFrames || time.Since(start) > 9*delay {
			t.Fatalf("sent %d frames in %v, want %d frames in at most 9 RTTs", frames, time.Since(start), wantFrames)
		}
		if writer.cc.window != udpMaxWindow || writer.cc.rtt != delay || writer.cc.rto <= delay {
			t.Fatalf("unexpected estimates %+v", writer.cc)
		}
	})
}

func TestAdaptiveUDPRepairsBurstInOneRound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const delay = 100 * time.Millisecond
		writer, reader, tx := simulatedStreams(t, delay)
		var seen [udpWindow]int
		tx.deliver = func(p []byte) {
			if p[0] == 'D' {
				seq := binary.BigEndian.Uint32(p[1:])
				seen[seq]++
				if seen[seq] == 1 && seq < 3 {
					time.Sleep(time.Millisecond)
					return
				}
			}
			reader.handleDatagram(p)
		}
		start := time.Now()
		payload := bytes.Repeat([]byte("x"), udpWindow*udpPayload)
		if n, err := writer.Write(payload); err != nil || n != len(payload) {
			t.Fatalf("write %d, %v", n, err)
		}
		for i, attempts := range seen {
			want := 1
			if i < 3 {
				want = 2
			}
			if attempts != want {
				t.Fatalf("seq %d: sent %d times, want %d", i, attempts, want)
			}
		}
		if elapsed := time.Since(start); elapsed > 250*time.Millisecond || writer.cc.window != udpWindow/2 {
			t.Fatalf("burst recovery took %v, window=%d", elapsed, writer.cc.window)
		}
		if writer.cc.rtt != delay {
			t.Fatalf("ambiguous retransmission skewed RTT: %v", writer.cc.rtt)
		}
	})
}

func TestAdaptiveUDPLegacyReorderWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const delay = 100 * time.Millisecond
		writer, reader, tx := simulatedStreams(t, delay)
		writer.cc.window = udpMaxWindow
		dropped := false
		tx.deliver = func(p []byte) {
			if p[0] == 'D' {
				seq := binary.BigEndian.Uint32(p[1:])
				if !dropped || seq-reader.expect >= udpWindow {
					dropped = true
					return
				}
			}
			reader.handleDatagram(p)
		}
		payload := bytes.Repeat([]byte("a"), udpMaxWindow*udpPayload)
		start := time.Now()
		if n, err := writer.Write(payload); err != nil || n != len(payload) {
			t.Fatalf("write %d, %v", n, err)
		}
		if elapsed := time.Since(start); elapsed > 6*delay || writer.cc.window < udpMaxWindow/2 || !bytes.Equal(reader.incoming.Bytes(), payload) {
			t.Fatalf("legacy recovery took %v with window=%d, delivered %d bytes", elapsed, writer.cc.window, reader.incoming.Len())
		}
	})
}

func TestAdaptiveUDPBackpressureAndStall(t *testing.T) {
	t.Run("consumer resumes", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			writer, reader, _ := simulatedStreams(t, 0)
			payload := bytes.Repeat([]byte("bounded!"), udpReceiveLimit/8+udpPayload)
			got := make([]byte, len(payload))
			done := make(chan error, 1)
			go func() {
				time.Sleep(200 * time.Millisecond)
				reader.mu.Lock()
				queued := reader.incoming.Len()
				reader.mu.Unlock()
				if queued > udpReceiveLimit || queued < udpReceiveLimit-udpPayload {
					t.Errorf("queued %d bytes", queued)
				}
				_, err := io.ReadFull(reader, got)
				done <- err
			}()
			if n, err := writer.Write(payload); err != nil || n != len(payload) {
				t.Fatalf("write %d, %v", n, err)
			}
			if err := <-done; err != nil || !bytes.Equal(got, payload) {
				t.Fatalf("resume: %v", err)
			}
		})
	})
	t.Run("no progress", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			writer, reader, tx := simulatedStreams(t, 0)
			var sends []time.Time
			tx.deliver = func(p []byte) {
				if p[0] == 'D' && binary.BigEndian.Uint32(p[1:]) == 1 {
					sends = append(sends, time.Now())
					return
				}
				reader.handleDatagram(p)
			}
			start := time.Now()
			n, err := writer.Write(make([]byte, 2*udpPayload))
			if n != udpPayload || err == nil || time.Since(start) != udpStall || len(sends) < 2 || len(sends) > 10 {
				t.Fatalf("partial write %d, %v, elapsed %v, attempts %d", n, err, time.Since(start), len(sends))
			}
			for i := 2; i < len(sends); i++ {
				if sends[i].Sub(sends[i-1]) < sends[i-1].Sub(sends[i-2]) {
					t.Fatalf("missing backoff %v", sends)
				}
			}
		})
	})
}
