package schedule

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

const udpPayload = 1000

// udpStream carries a reliable byte stream on a punched UDP socket.
// Stop-and-wait is enough for the mount handshake and stays inside the dial budget.
type udpStream struct {
	conn     net.PacketConn
	peer     net.Addr
	mu       sync.Mutex
	cond     *sync.Cond
	incoming []byte
	expect   uint32
	nextSend uint32
	pending  uint32
	gotAck   bool
	readErr  error
}

func newUDPStream(conn net.PacketConn, peer net.Addr) *udpStream {
	stream := &udpStream{conn: conn, peer: peer}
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
	written := 0
	for len(p) > 0 {
		n := len(p)
		if n > udpPayload {
			n = udpPayload
		}
		if err := s.writeChunk(p[:n]); err != nil {
			if written > 0 {
				return written, err
			}
			return 0, err
		}
		written += n
		p = p[n:]
	}
	return written, nil
}

func (s *udpStream) Close() error {
	s.finish(io.EOF)
	return s.conn.Close()
}

func (s *udpStream) writeChunk(payload []byte) error {
	s.mu.Lock()
	seq := s.nextSend
	s.nextSend++
	s.pending = seq
	s.gotAck = false
	s.mu.Unlock()

	packet := make([]byte, 7+len(payload))
	packet[0] = 'D'
	binary.BigEndian.PutUint32(packet[1:], seq)
	binary.BigEndian.PutUint16(packet[5:], uint16(len(payload)))
	copy(packet[7:], payload)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := s.conn.WriteTo(packet, s.peer); err != nil {
			return err
		}
		time.Sleep(5 * time.Millisecond)
		s.mu.Lock()
		got := s.gotAck && s.pending == seq
		s.mu.Unlock()
		if got {
			return nil
		}
	}
	return errors.New("udp stream ack timeout")
}

func (s *udpStream) readLoop() {
	buf := make([]byte, 2048)
	for {
		_ = s.conn.SetReadDeadline(time.Now().Add(30 * time.Second))
		n, _, err := s.conn.ReadFrom(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			s.finish(err)
			return
		}
		if n >= len(punchMagic) && string(buf[:len(punchMagic)]) == punchMagic {
			continue
		}
		if n < 5 {
			continue
		}
		kind := buf[0]
		seq := binary.BigEndian.Uint32(buf[1:5])
		switch kind {
		case 'A':
			s.noteAck(seq)
		case 'D':
			if n < 7 {
				continue
			}
			length := int(binary.BigEndian.Uint16(buf[5:7]))
			if length < 0 || 7+length > n {
				continue
			}
			payload := append([]byte(nil), buf[7:7+length]...)
			s.acceptData(seq, payload)
		}
	}
}

func (s *udpStream) noteAck(seq uint32) {
	s.mu.Lock()
	if seq == s.pending {
		s.gotAck = true
	}
	s.mu.Unlock()
}

func (s *udpStream) acceptData(seq uint32, payload []byte) {
	s.mu.Lock()
	shouldAck := false
	if seq == s.expect {
		s.incoming = append(s.incoming, payload...)
		s.expect++
		s.cond.Broadcast()
		shouldAck = true
	} else if seq < s.expect {
		shouldAck = true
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
	}
	s.cond.Broadcast()
	s.mu.Unlock()
}
