package schedule

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"slices"
	"testing"
	"time"
)

// Data frames are emitted by a single writer, with ascending sequence numbers
// on first transmission. Count repeated sends without retaining a packet log.
type benchmarkDataConn struct {
	net.PacketConn
	next            uint32
	frames, retries int64
}

func (c *benchmarkDataConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	if p[0] == 'D' {
		c.frames++
		if binary.BigEndian.Uint32(p[1:]) == c.next {
			c.next++
		} else {
			c.retries++
		}
	}
	return c.PacketConn.WriteTo(p, addr)
}

type benchmarkACK struct {
	at     time.Time
	packet []byte
	addr   net.Addr
}

type benchmarkACKConn struct {
	net.PacketConn
	delay time.Duration
	queue chan benchmarkACK
}

func (c *benchmarkACKConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	if p[0] != 'A' || c.delay == 0 {
		return c.PacketConn.WriteTo(p, addr)
	}
	c.queue <- benchmarkACK{time.Now().Add(c.delay), bytes.Clone(p), addr}
	return len(p), nil
}

// Delay ACKs in order without sleeping on the receiver's read loop or
// multiplying the simulated delay by the number of packets in flight.
func (c *benchmarkACKConn) deliver(done chan struct{}) {
	defer close(done)
	for ack := range c.queue {
		time.Sleep(time.Until(ack.at))
		_, _ = c.PacketConn.WriteTo(ack.packet, ack.addr)
	}
}

// Run with -bench '^BenchmarkUDPStream$' -benchtime=1x -count=3 to compare
// fresh connections. Longer runs also include transfers on a warm stream.
func BenchmarkUDPStream(b *testing.B) {
	for _, delay := range []time.Duration{0, 50 * time.Millisecond, 100 * time.Millisecond} {
		b.Run(delay.String(), func(b *testing.B) {
			left, err := listenPunchSocket()
			if err != nil {
				b.Fatal(err)
			}
			right, err := listenPunchSocket()
			if err != nil {
				_ = left.Close()
				b.Fatal(err)
			}
			tx := &benchmarkDataConn{PacketConn: left}
			rx := &benchmarkACKConn{PacketConn: right, delay: delay, queue: make(chan benchmarkACK, 512)}
			done := make(chan struct{})
			go rx.deliver(done)
			writer := newUDPStream(tx, right.LocalAddr())
			reader := newUDPStream(rx, left.LocalAddr())
			defer func() {
				_ = writer.Close()
				_ = reader.Close()
				close(rx.queue)
				<-done
			}()
			payload := make([]byte, 256<<10)
			for i := range payload {
				payload[i] = byte(i + i/997)
			}
			got := make([]byte, len(payload))
			b.SetBytes(int64(len(payload)))
			for b.Loop() {
				read := make(chan error, 1)
				go func() { _, err := io.ReadFull(reader, got); read <- err }()
				for block := range slices.Chunk(payload, 32<<10) {
					if n, err := writer.Write(block); err != nil || n != len(block) {
						b.Fatalf("wrote %d bytes: %v", n, err)
					}
				}
				select {
				case err := <-read:
					if err != nil || !bytes.Equal(got, payload) {
						b.Fatalf("incorrect received data: %v", err)
					}
				case <-time.After(5 * time.Second):
					b.Fatal("timed out reading acknowledged data")
				}
			}
			b.ReportMetric(float64(tx.frames)/float64(b.N), "frames/op")
			b.ReportMetric(float64(tx.retries)/float64(b.N), "retries/op")
			b.ReportMetric(float64(b.N)*float64(len(payload))/1024/b.Elapsed().Seconds(), "KiB/s")
		})
	}
}
