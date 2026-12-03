package schedule

import (
	"net"
	"time"
)

const punchMagic = "devmount-punch-v1"

// AttemptPunch writes punchMagic to each peer until one answers or the timeout
// elapses. The timeout is the caller's bound; the desktop dial budget stays
// unchanged because callers keep this well under a second.
func AttemptPunch(conn net.PacketConn, peers []string, timeout time.Duration) (net.Addr, bool) {
	if conn == nil || timeout <= 0 {
		return nil, false
	}
	targets := resolveUDP(peers)
	if len(targets) == 0 {
		return nil, false
	}
	payload := []byte(punchMagic)
	buf := make([]byte, 256)
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, peer := range targets {
			_, _ = conn.WriteTo(payload, peer)
		}
		remain := time.Until(deadline)
		slice := 20 * time.Millisecond
		if remain < slice {
			slice = remain
		}
		if slice <= 0 {
			break
		}
		_ = conn.SetReadDeadline(time.Now().Add(slice))
		n, addr, err := conn.ReadFrom(buf)
		if err == nil && n >= len(punchMagic) && string(buf[:len(punchMagic)]) == punchMagic {
			_ = conn.SetReadDeadline(time.Time{})
			return addr, true
		}
	}
	_ = conn.SetReadDeadline(time.Time{})
	return nil, false
}

func resolveUDP(peers []string) []net.Addr {
	var targets []net.Addr
	for _, peer := range peers {
		if peer == "" {
			continue
		}
		addr, err := net.ResolveUDPAddr("udp", peer)
		if err != nil {
			continue
		}
		targets = append(targets, addr)
	}
	return targets
}

func listenPunchSocket() (*net.UDPConn, error) {
	return net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
}
