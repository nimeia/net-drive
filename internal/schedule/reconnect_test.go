package schedule

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"
)

func TestClosingEndpointDrainsActiveConnection(t *testing.T) {
	svc, addr := startScheduleService(t)
	registerWorkspace(t, addr, "close", startEcho(t), nil, nil)
	ep := dialWorkspace(t, addr, "close", nil, nil, svc)
	conn, err := net.DialTimeout("tcp", ep.Addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	var one [1]byte
	if _, err := io.ReadFull(conn, one[:]); err != nil {
		t.Fatal(err)
	}
	if err := ep.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Read(one[:]); err == nil {
		t.Fatal("connection remained usable after Close")
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("timed out waiting for the active route to close")
	}
}

func TestRetiringSessionsBoundsHistoryAndClosesUnpairedRelay(t *testing.T) {
	s := NewService()
	if err := s.registry.Register("test", "registration"); err != nil {
		t.Fatal(err)
	}
	for range eventLimit + 2 {
		ticket, err := s.registry.Issue("test")
		if err != nil {
			t.Fatal(err)
		}
		local, remote := net.Pipe()
		session := &attachSession{path: "relay", client: &relaySide{conn: local}, expiry: time.NewTimer(time.Hour)}
		s.sessions[ticket] = session
		s.retire(ticket, session)
		s.retire(ticket, session)
		_ = remote.SetReadDeadline(time.Now().Add(time.Second))
		_, err = remote.Read(make([]byte, 1))
		_ = remote.Close()
		if err != io.EOF || session.client != nil || session.workspace != nil {
			t.Fatalf("unpaired relay was retained: %v", err)
		}
	}
	if len(s.sessions) != eventLimit || len(s.registry.tickets) != 0 {
		t.Fatalf("retained %d sessions and %d tickets", len(s.sessions), len(s.registry.tickets))
	}
}

type dropFirstAck struct {
	net.PacketConn
	dropped bool
}

func (p *dropFirstAck) WriteTo(packet []byte, addr net.Addr) (int, error) {
	if packet[0] == 'A' && !p.dropped {
		p.dropped = true
		return len(packet), nil
	}
	return p.PacketConn.WriteTo(packet, addr)
}

func TestUDPStreamLostAckAndClose(t *testing.T) {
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
	writer := newUDPStream(left, right.LocalAddr())
	reader := newUDPStream(&dropFirstAck{PacketConn: right}, left.LocalAddr())
	defer reader.Close()
	defer writer.Close()
	payload := bytes.Repeat([]byte("reconnect"), 35000)
	writeDone := make(chan error, 1)
	go func() {
		_, err := writer.Write(payload)
		_ = writer.Close()
		writeDone <- err
	}()
	readDone := make(chan error, 1)
	var data []byte
	go func() {
		var err error
		data, err = io.ReadAll(reader)
		readDone <- err
	}()
	select {
	case err := <-readDone:
		if err != nil || !bytes.Equal(data, payload) {
			t.Fatalf("received %d bytes, err = %v", len(data), err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("UDP stream failed to finish")
	}
	if err := <-writeDone; err != nil {
		t.Fatal(err)
	}
}
