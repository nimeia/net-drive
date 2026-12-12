package schedule

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

const (
	udpPayload      = 1000
	udpWindow       = 16
	udpReceiveLimit = 256 << 10
	udpRetry        = 20 * time.Millisecond
	udpStall        = 3 * time.Second
)

// udpStream carries a reliable byte stream on a punched UDP socket.
// Packet and ACK formats remain compatible with single-packet peers. A small
// window covers packet latency without an unbounded per-connection queue.
type udpStream struct {
	conn      net.PacketConn
	peer      net.Addr
	mu        sync.Mutex
	cond      *sync.Cond
	incoming  []byte
	expect    uint32
	reordered [udpWindow][]byte
	writeMu   sync.Mutex
	nextSend  uint32
	acks      chan uint32
	stopped   chan struct{}
	done      chan struct{}
	shared    bool
	closeOnce sync.Once
	readErr   error
}

func newUDPStream(conn net.PacketConn, peer net.Addr) *udpStream {
	return startUDPStream(conn, peer, false)
}

// A workspace lends its punch socket to one stream at a time. Its reader must
// finish before another attach can start using that socket.
func startUDPStream(conn net.PacketConn, peer net.Addr, shared bool) *udpStream {
	stream := &udpStream{conn: conn, peer: peer, shared: shared, acks: make(chan uint32, 4*udpWindow), stopped: make(chan struct{}), done: make(chan struct{})}
	stream.cond = sync.NewCond(&stream.mu)
	go stream.readLoop()
	return stream
}

func (s *udpStream) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.incoming) == 0 && s.readErr == nil {
		s.cond.Wait()
	}
	if len(s.incoming) == 0 {
		if s.readErr == io.EOF || errors.Is(s.readErr, net.ErrClosed) {
			return 0, io.EOF
		}
		return 0, s.readErr
	}
	n := copy(p, s.incoming)
	s.incoming = s.incoming[n:]
	return n, nil
}

func (s *udpStream) Write(p []byte) (int, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if len(p) == 0 {
		return 0, nil
	}
	type flight struct {
		packet []byte
		sent   time.Time
		acked  bool
	}
	var window [udpWindow]flight
	base := s.nextSend
	written := 0
	lastProgress := time.Now()
	retry := time.NewTicker(udpRetry)
	defer retry.Stop()
	for len(p) > 0 || base != s.nextSend {
		for len(p) > 0 && s.nextSend-base < udpWindow {
			select {
			case <-s.stopped:
				return written, io.ErrClosedPipe
			default:
			}
			n := min(len(p), udpPayload)
			seq := s.nextSend
			slot := &window[seq%udpWindow]
			if cap(slot.packet) < 7+n {
				slot.packet = make([]byte, 7+n)
			}
			packet := slot.packet[:7+n]
			packet[0] = 'D'
			binary.BigEndian.PutUint32(packet[1:], seq)
			binary.BigEndian.PutUint16(packet[5:], uint16(n))
			copy(packet[7:], p[:n])
			if _, err := s.conn.WriteTo(packet, s.peer); err != nil {
				s.finish(err)
				return written, err
			}
			*slot = flight{packet: packet, sent: time.Now()}
			p = p[n:]
			s.nextSend++
		}
		select {
		case seq := <-s.acks:
			if seq-base >= s.nextSend-base {
				continue
			}
			window[seq%udpWindow].acked = true
			// Only an acknowledged contiguous prefix can be returned to the
			// caller. Unsigned differences also cover uint32 sequence rollover.
			for base != s.nextSend && window[base%udpWindow].acked {
				written += len(window[base%udpWindow].packet) - 7
				base++
				lastProgress = time.Now()
			}
		case now := <-retry.C:
			if now.Sub(lastProgress) >= udpStall {
				err := errors.New("udp stream ack timeout")
				s.finish(err)
				return written, err
			}
			for seq := base; seq != s.nextSend; seq++ {
				slot := &window[seq%udpWindow]
				if slot.acked || now.Sub(slot.sent) < udpRetry {
					continue
				}
				if _, err := s.conn.WriteTo(slot.packet, s.peer); err != nil {
					s.finish(err)
					return written, err
				}
				slot.sent = now
			}
		case <-s.stopped:
			return written, io.ErrClosedPipe
		}
	}
	return written, nil
}

func (s *udpStream) Close() error {
	var err error
	s.closeOnce.Do(func() {
		s.finish(io.EOF)
		// Best-effort end-of-stream. The idle deadline covers lost closes.
		_, _ = s.conn.WriteTo([]byte{'F', 0, 0, 0, 0}, s.peer)
		if s.shared {
			_ = s.conn.SetReadDeadline(time.Now())
		} else {
			err = s.conn.Close()
		}
		<-s.done
		if s.shared {
			_ = s.conn.SetReadDeadline(time.Time{})
		}
	})
	return err
}

func (s *udpStream) readLoop() {
	defer close(s.done)
	buf := make([]byte, 2048)
	peer := s.peer.String()
	idle := time.Now().Add(2 * time.Minute)
	for {
		s.mu.Lock()
		if s.readErr != nil {
			s.mu.Unlock()
			return
		}
		_ = s.conn.SetReadDeadline(idle)
		s.mu.Unlock()
		n, addr, err := s.conn.ReadFrom(buf)
		if err != nil {
			s.finish(err)
			return
		}
		if addr.String() != peer {
			continue
		}
		idle = time.Now().Add(2 * time.Minute)
		if n >= len(punchMagic) && string(buf[:len(punchMagic)]) == punchMagic {
			continue
		}
		if n < 5 {
			continue
		}
		kind := buf[0]
		seq := binary.BigEndian.Uint32(buf[1:5])
		switch kind {
		case 'F':
			s.finish(io.EOF)
			return
		case 'A':
			// Never block the reader on a late or duplicate ACK.
			select {
			case s.acks <- seq:
			default:
			}
		case 'D':
			if n < 7 {
				continue
			}
			length := int(binary.BigEndian.Uint16(buf[5:7]))
			if length == 0 || length > udpPayload || 7+length != n {
				continue
			}
			s.acceptData(seq, buf[7:7+length])
		}
	}
}

func (s *udpStream) acceptData(seq uint32, payload []byte) {
	s.mu.Lock()
	distance := seq - s.expect
	shouldAck := true
	switch {
	case int32(distance) < 0:
		// Duplicate of an already delivered packet, possibly a lost ACK.
	case distance == 0 && len(s.incoming)+len(payload) <= udpReceiveLimit:
		s.incoming = append(s.incoming, payload...)
		s.expect++
		for s.reordered[s.expect%udpWindow] != nil {
			i := s.expect % udpWindow
			s.incoming = append(s.incoming, s.reordered[i]...)
			s.reordered[i] = nil
			s.expect++
		}
		s.cond.Broadcast()
	case distance > 0 && distance < udpWindow && len(s.incoming)+(int(distance)+1)*udpPayload <= udpReceiveLimit:
		// Reserve space for every earlier missing packet. Retain a copy
		// because readLoop reuses its datagram buffer after returning.
		i := seq % udpWindow
		if s.reordered[i] == nil {
			s.reordered[i] = append([]byte(nil), payload...)
		}
	default:
		// Withhold the ACK until the consumer frees receive capacity.
		shouldAck = false
	}
	s.mu.Unlock()
	if shouldAck {
		s.sendAck(seq)
	}
}

func (s *udpStream) sendAck(seq uint32) {
	packet := make([]byte, 5)
	packet[0] = 'A'
	binary.BigEndian.PutUint32(packet[1:], seq)
	_, _ = s.conn.WriteTo(packet, s.peer)
}

func (s *udpStream) finish(err error) {
	if err == nil {
		err = io.EOF
	}
	s.mu.Lock()
	if s.readErr == nil {
		s.readErr = err
		close(s.stopped)
	}
	s.cond.Broadcast()
	s.mu.Unlock()
}
