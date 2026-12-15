package schedule

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"sync"
	"time"
)

// One reader owns the workspace's advertised UDP mapping. Probes identify
// a pending ticket. After the exchange each client has its own source port
// and stream, but no stream can close the socket or change its deadlines.
type workspaceUDP struct {
	conn   *net.UDPConn
	done   chan struct{}
	mu     sync.Mutex
	probes map[string]chan netip.AddrPort
	peers  map[netip.AddrPort]*udpPeer
}

type udpPeer struct {
	stream *udpStream
	last   time.Time
	probe  string
	ack    []byte
}

func newWorkspaceUDP(conn *net.UDPConn) *workspaceUDP {
	if conn == nil {
		return nil
	}
	// Allow bursts from several concurrent senders on the shared binding.
	_ = conn.SetReadBuffer(1 << 20)
	m := &workspaceUDP{
		conn: conn, done: make(chan struct{}),
		probes: make(map[string]chan netip.AddrPort),
		peers:  make(map[netip.AddrPort]*udpPeer),
	}
	go m.readLoop()
	return m
}

func (m *workspaceUDP) close() {
	_ = m.conn.Close()
	<-m.done
}

const udpIdleTimeout = 2 * time.Minute

func (m *workspaceUDP) readLoop() {
	defer close(m.done)
	// The socket deadline drives periodic idle expiry even on a quiet workspace.
	// Check the clock on traffic too, so busy peers cannot keep idle ones alive.
	var check time.Time
	var buf [2048]byte
	for {
		if now := time.Now(); !now.Before(check) {
			m.expire(now)
			check = now.Add(10 * time.Second)
			_ = m.conn.SetReadDeadline(check)
		}
		n, addr, err := m.conn.ReadFromUDPAddrPort(buf[:])
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if !errors.Is(err, os.ErrDeadlineExceeded) {
				// Some platforms deliver an unreachable peer's ICMP error on the
				// next read. Keep reading for the other clients without a busy loop.
				time.Sleep(time.Millisecond)
			}
			continue
		}
		if n < 5 {
			continue
		}
		addr = netip.AddrPortFrom(addr.Addr().Unmap(), addr.Port())
		switch buf[0] {
		case 'd':
			m.receiveProbe(addr, buf[:n])
			continue
		case 'A', 'D', 'F':
		default:
			continue
		}
		m.mu.Lock()
		peer := m.peers[addr]
		if peer != nil {
			peer.last = time.Now()
			peer.ack = nil
		}
		m.mu.Unlock()
		if peer != nil {
			peer.stream.handleDatagram(buf[:n])
		}
	}
}

func (m *workspaceUDP) receiveProbe(addr netip.AddrPort, packet []byte) {
	m.mu.Lock()
	if peer := m.peers[addr]; peer != nil {
		// A client may retry if the initial response was lost. Only
		// answer a matching probe, and only until data starts flowing.
		ack := peer.ack
		m.mu.Unlock()
		if ack != nil && string(packet) == peer.probe {
			_, _ = m.conn.WriteToUDPAddrPort(ack, addr)
		}
		return
	}
	if ch := m.probes[string(packet)]; ch != nil {
		select {
		case ch <- addr:
		default:
		}
	}
	m.mu.Unlock()
}

func (m *workspaceUDP) expire(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, peer := range m.peers {
		if now.Sub(peer.last) >= udpIdleTimeout {
			peer.stream.finish(os.ErrDeadlineExceeded)
		}
	}
}

// A probe is registered before sending the invitation. With legacy peers
// only one untagged handshake can be pending at once.
func (m *workspaceUDP) punch(ctx context.Context, peers []string, timeout time.Duration, ticket string) *udpStream {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	targets := resolveUDP(ctx, peers)
	if len(targets) == 0 {
		return nil
	}
	invite, expected := []byte(punchMagic), punchMagic
	var ack []byte
	if ticket != "" {
		invite = punchPacket(ticket, "invite")
		expected = string(punchPacket(ticket, "probe"))
		ack = punchPacket(ticket, "ack")
	}
	found := make(chan netip.AddrPort, 1)
	m.mu.Lock()
	if m.probes[expected] != nil {
		m.mu.Unlock()
		return nil
	}
	m.probes[expected] = found
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.probes, expected)
		m.mu.Unlock()
	}()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for ctx.Err() == nil {
		for _, target := range targets {
			_, _ = m.conn.WriteTo(invite, target)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-m.done:
			return nil
		case <-tick.C:
			continue
		case addr := <-found:
			if ticket == "" && !containsTarget(targets, addr) {
				continue
			}
			m.mu.Lock()
			if m.peers[addr] != nil {
				m.mu.Unlock()
				return nil
			}
			remote := net.UDPAddrFromAddrPort(addr)
			stream := newSharedUDPStream(m.conn, remote)
			m.peers[addr] = &udpPeer{stream: stream, last: time.Now(), probe: expected, ack: ack}
			m.mu.Unlock()
			if ack != nil {
				_, _ = m.conn.WriteToUDP(ack, remote)
			}
			return stream
		}
	}
	return nil
}

func containsTarget(targets []*net.UDPAddr, addr netip.AddrPort) bool {
	for _, target := range targets {
		a := target.AddrPort()
		if a.Addr().Unmap() == addr.Addr() && a.Port() == addr.Port() {
			return true
		}
	}
	return false
}

func (m *workspaceUDP) release(stream *udpStream) {
	addr := stream.peer.(*net.UDPAddr).AddrPort()
	m.mu.Lock()
	if peer := m.peers[addr]; peer != nil && peer.stream == stream {
		delete(m.peers, addr)
	}
	m.mu.Unlock()
}
