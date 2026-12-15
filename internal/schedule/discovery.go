package schedule

import (
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"
)

const (
	opDiscover       = "discover"
	discoveryPrefix  = "devmount-map-v1:"
	discoveryTimeout = 350 * time.Millisecond
)

// Each TCP exchange requests one observation of the same socket used for
// punching. The UDP listener never responds or forwards arbitrary datagrams.
type discovery struct {
	conn    *net.UDPConn
	done    chan struct{}
	pending sync.Map // nonce -> chan string
}

func listenDiscovery(addr net.Addr) *discovery {
	a, ok := addr.(*net.TCPAddr)
	if !ok {
		return nil
	}
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: a.IP, Port: a.Port, Zone: a.Zone})
	if err != nil {
		// A TCP-only scheduler can still serve LAN candidates and relay.
		return nil
	}
	d := &discovery{conn: conn, done: make(chan struct{})}
	go d.readLoop()
	return d
}

func (d *discovery) readLoop() {
	defer close(d.done)
	var buf [128]byte
	for {
		n, addr, err := d.conn.ReadFromUDPAddrPort(buf[:])
		if err != nil {
			if n > 0 { // Truncated datagram on Windows.
				continue
			}
			return
		}
		if n != len(discoveryPrefix)+32 || string(buf[:len(discoveryPrefix)]) != discoveryPrefix {
			continue
		}
		if v, ok := d.pending.Load(string(buf[len(discoveryPrefix):n])); ok {
			addr = netip.AddrPortFrom(addr.Addr().Unmap(), addr.Port())
			select {
			case v.(chan string) <- addr.String():
			default:
			}
		}
	}
}

func (d *discovery) observe(write func(message) error, local []string) []string {
	nonce, err := newTicket()
	if err != nil {
		return local
	}
	result := make(chan string, 1)
	d.pending.Store(nonce, result)
	defer d.pending.Delete(nonce)
	if err := write(message{Op: opDiscover, Nonce: nonce}); err != nil {
		return local
	}
	select {
	case addr := <-result:
		if !slices.Contains(local, addr) {
			return append([]string{addr}, local...)
		}
	case <-d.done:
	case <-time.After(discoveryTimeout):
	}
	return local
}

func sendObservation(punch *net.UDPConn, control net.Conn, nonce string) {
	addr, ok := control.RemoteAddr().(*net.TCPAddr)
	if punch == nil || !ok || len(nonce) != 32 {
		return
	}
	target := &net.UDPAddr{IP: addr.IP, Port: addr.Port, Zone: addr.Zone}
	_, _ = punch.WriteToUDP([]byte(discoveryPrefix+nonce), target)
}

// Use the scheduler route's local interface. Do not advertise a wildcard,
// an unrelated adapter or the file service's loopback address as the UDP peer.
func openPunchSocket(control net.Conn, explicit []string) (*net.UDPConn, []string) {
	a, ok := control.LocalAddr().(*net.TCPAddr)
	if !ok || (explicit != nil && len(explicit) == 0) {
		return nil, nil
	}
	punch, err := net.ListenUDP("udp", &net.UDPAddr{IP: a.IP, Zone: a.Zone})
	if err != nil {
		return nil, nil
	}
	_ = punch.SetReadBuffer(udpReceiveLimit)
	return punch, listed(explicit, punch.LocalAddr().String())
}

func defaultTCPCandidate(bridge string, control net.Conn) string {
	host, port, err := net.SplitHostPort(bridge)
	if err == nil && (host == "" || net.ParseIP(host).IsUnspecified()) {
		if local, ok := control.LocalAddr().(*net.TCPAddr); ok {
			return net.JoinHostPort(local.IP.String(), port)
		}
	}
	return bridge
}
