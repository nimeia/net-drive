package schedule

import (
	"bytes"
	"context"
	"crypto/sha256"
	"net"
	"time"
)

const punchMagic = "devmount-punch-v1"

// AttemptPunch is the original exchange for peers without readiness support.
func AttemptPunch(conn net.PacketConn, peers []string, timeout time.Duration) (net.Addr, bool) {
	return punchPeer(context.Background(), conn, peers, timeout, "")
}

// A workspace sends invitations to create its mapping. The client requires a
// reply to its own probe. Queued invitations, including those for an earlier
// attach on a reused socket, can never establish a route.
func punchPeer(ctx context.Context, conn net.PacketConn, peers []string, timeout time.Duration, ticket string) (net.Addr, bool) {
	if conn == nil || timeout <= 0 {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	targets := resolveUDP(ctx, peers)
	if len(targets) == 0 {
		return nil, false
	}
	payload, expected := []byte(punchMagic), []byte(punchMagic)
	if ticket != "" {
		payload, expected = punchPacket(ticket, "probe"), punchPacket(ticket, "ack")
	}
	buf := make([]byte, 256)
	deadline, _ := ctx.Deadline()
	defer conn.SetReadDeadline(time.Time{})
	for ctx.Err() == nil && time.Now().Before(deadline) {
		for _, peer := range targets {
			_, _ = conn.WriteTo(payload, peer)
		}
		next := time.Now().Add(min(20*time.Millisecond, time.Until(deadline)))
		_ = conn.SetReadDeadline(next)
		for ctx.Err() == nil && time.Now().Before(next) {
			n, addr, err := conn.ReadFrom(buf)
			if err != nil {
				if remaining := time.Until(next); remaining > 0 {
					time.Sleep(remaining)
				}
				break
			}
			if !bytes.Equal(buf[:n], expected) {
				continue
			}
			// A legacy invitation can cross our probe before the workspace
			// installs its waiter. Repeat once to the matching candidate.
			// A ticketed ACK already proves the workspace saw our probe.
			if ticket == "" {
				for _, target := range targets {
					if target.String() == addr.String() {
						_, _ = conn.WriteTo(payload, target)
						break
					}
				}
			}
			return addr, true
		}
	}
	return nil, false
}

func punchPacket(ticket, kind string) []byte {
	sum := sha256.Sum256([]byte("devmount-punch-v2/" + kind + "/" + ticket))
	return append([]byte("devmount-punch-v2:"), sum[:]...)
}

func resolveUDP(ctx context.Context, peers []string) []*net.UDPAddr {
	var targets []*net.UDPAddr
	for _, peer := range peers {
		host, port, err := net.SplitHostPort(peer)
		if err != nil || host == "" || ctx.Err() != nil {
			continue
		}
		p, err := net.DefaultResolver.LookupPort(ctx, "udp", port)
		if err != nil {
			continue
		}
		ips, _ := net.DefaultResolver.LookupIPAddr(ctx, host)
		for _, ip := range ips {
			targets = append(targets, &net.UDPAddr{IP: ip.IP, Zone: ip.Zone, Port: p})
		}
	}
	return targets
}
