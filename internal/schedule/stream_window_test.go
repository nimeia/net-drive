package schedule

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"slices"
	"sync"
	"testing"
	"time"
)

type reorderedDatagrams struct {
	net.PacketConn
	mu          sync.Mutex
	seen        map[uint32]int
	beforeRetry int
}

func (d *reorderedDatagrams) WriteTo(packet []byte, addr net.Addr) (int, error) {
	if packet[0] == 'D' {
		seq := binary.BigEndian.Uint32(packet[1:])
		d.mu.Lock()
		d.seen[seq]++
		discard := seq == 0 && d.seen[seq] == 1
		if seq == 0 && d.seen[seq] == 2 {
			d.beforeRetry = len(d.seen)
		}
		d.mu.Unlock()
		if discard {
			return len(packet), nil
		}
	}
	return d.PacketConn.WriteTo(packet, addr)
}

func TestUDPWindowReordersAndRetriesMissingData(t *testing.T) {
	left, err := listenPunchSocket()
	if err != nil {
		t.Fatal(err)
	}
	defer left.Close()
	right, err := listenPunchSocket()
	if err != nil {
		t.Fatal(err)
	}
	defer right.Close()
	out := &reorderedDatagrams{PacketConn: left, seen: make(map[uint32]int)}
	writer := newUDPStream(out, right.LocalAddr())
	reader := newUDPStream(right, left.LocalAddr())
	defer writer.Close()
	defer reader.Close()
	timeout := time.AfterFunc(8*time.Second, func() { _ = reader.Close() })
	defer timeout.Stop()
	payload := make([]byte, 2*udpPayload*udpWindow+17)
	for i := range payload {
		payload[i] = byte(i / udpPayload)
	}
	done := make(chan error, 1)
	go func() {
		n, err := writer.Write(payload)
		if err == nil && n != len(payload) {
			err = io.ErrShortWrite
		}
		done <- err
	}()
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(reader, got); err != nil || !bytes.Equal(payload, got) {
		t.Fatalf("out-of-order reassembly failed: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	out.mu.Lock()
	defer out.mu.Unlock()
	if out.beforeRetry != udpWindow || out.seen[0] < 2 {
		t.Fatalf("sent %d packets before retry, first packet sent %d times", out.beforeRetry, out.seen[0])
	}
}

func TestUDPWindowRolloverAndReceiveBound(t *testing.T) {
	conn, err := listenPunchSocket()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	s := &udpStream{conn: conn, peer: conn.LocalAddr(), expect: ^uint32(0)}
	s.cond = sync.NewCond(&s.mu)
	s.acceptData(0, []byte("b"))
	s.acceptData(0, []byte("other"))
	s.acceptData(^uint32(0), []byte("a"))
	s.acceptData(^uint32(0), []byte("dup"))
	if s.incoming.String() != "ab" || s.expect != 1 {
		t.Fatalf("rollover %q next %d", s.incoming.String(), s.expect)
	}
	s.incoming.Reset()
	s.incoming.Write(make([]byte, udpReceiveLimit-udpPayload))
	s.acceptData(2, make([]byte, udpPayload))
	s.acceptData(1, make([]byte, udpPayload))
	if s.incoming.Len() != udpReceiveLimit || s.expect != 2 || s.reordered[2] != nil {
		t.Fatal("receiver exceeded its buffer limit")
	}
	if _, err := io.ReadFull(s, make([]byte, udpReceiveLimit)); err != nil {
		t.Fatal(err)
	}
	if s.incoming.Cap() != 0 {
		t.Fatalf("drained stream retained %d bytes", s.incoming.Cap())
	}
	s.acceptData(2, []byte("next"))
	var got [4]byte
	if _, err := io.ReadFull(s, got[:]); err != nil || string(got[:]) != "next" {
		t.Fatalf("read after draining receive window: %q %v", got, err)
	}
}

func TestRemoteCandidateFiltering(t *testing.T) {
	input := []string{"127.0.0.1:66", "[::1]:66", "0.0.0.0:66", "localhost:66", "192.0.2.1:66", "host.example:66"}
	if got := peerCandidates(input, false); !slices.Equal(got, input[4:]) {
		t.Fatalf("remote candidates %v", got)
	}
	if got := peerCandidates(input, true); !slices.Equal(got, input) {
		t.Fatalf("local candidates %v", got)
	}
}
