package schedule

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"testing"
	"time"
)

func TestWorkspaceConcurrentUDPClients(t *testing.T) {
	svc, addr := startScheduleService(t)
	registerWorkspace(t, addr, "many", startEcho(t), []string{}, nil)
	const count = 6
	clients := make([]net.Conn, count)
	connect := func(t *testing.T, i int) {
		ep := dialWorkspace(t, addr, "many", nil, nil, svc)
		if ep.Path != "peer" {
			t.Fatalf("client %d chose %s while other clients were active", i, ep.Path)
		}
		c, err := net.DialTimeout("tcp", ep.Addr, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		clients[i] = c
	}
	for i := range clients {
		connect(t, i)
		defer clients[i].Close()
	}
	// Keep one client idle while its neighbors send larger, distinct payloads.
	for round := range 2 {
		t.Run(fmt.Sprintf("round%d", round), func(t *testing.T) {
			for i, c := range clients {
				if round == 0 && i == 0 {
					continue
				}
				t.Run(fmt.Sprintf("client%d", i), func(t *testing.T) {
					t.Parallel()
					_ = c.SetDeadline(time.Now().Add(8 * time.Second))
					payload := bytes.Repeat([]byte{byte(i), byte(round), 0x42}, 48000+i)
					if _, err := c.Write(payload); err != nil {
						t.Fatal(err)
					}
					got := make([]byte, len(payload))
					if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, payload) {
						t.Fatalf("bad echo on client %d: %v", i, err)
					}
				})
			}
		})
		if round == 0 {
			_ = clients[1].Close()
			connect(t, 1)
			defer clients[1].Close()
		}
	}
	snap := svc.Snapshot()
	if len(snap.Sessions) != count+1 || snap.RelayBytes != 0 {
		t.Fatalf("%d sessions with %d relay bytes", len(snap.Sessions), snap.RelayBytes)
	}
	for _, s := range snap.Sessions {
		if s.Via != "udp" {
			t.Fatalf("unexpected route %s", s.Via)
		}
	}
}

func TestSimultaneousWorkspacePunches(t *testing.T) {
	svc, addr := startScheduleService(t)
	registerWorkspace(t, addr, "simultaneous", startEcho(t), []string{}, nil)
	t.Run("connect", func(t *testing.T) {
		for i := range 8 {
			t.Run(fmt.Sprint(i), func(t *testing.T) {
				t.Parallel()
				ep := dialWorkspace(t, addr, "simultaneous", nil, nil, svc)
				if ep.Path != "peer" {
					t.Fatal("concurrent attach fell back to relay")
				}
				exchangePayload(t, ep.Addr, t.Name())
			})
		}
	})
	if svc.RelayBytes() != 0 {
		t.Fatal("unexpected relay traffic")
	}
}

func TestWorkspaceUDPPeerLifecycle(t *testing.T) {
	server, err := listenPunchSocket()
	if err != nil {
		t.Fatal(err)
	}
	m := newWorkspaceUDP(server)
	defer m.close()
	client, err := listenPunchSocket()
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	punch := func(ticket string) *udpStream {
		t.Helper()
		done := make(chan *udpStream, 1)
		go func() { done <- m.punch(t.Context(), []string{client.LocalAddr().String()}, time.Second, ticket) }()
		_, ok := punchPeer(t.Context(), client, []string{server.LocalAddr().String()}, time.Second, ticket)
		stream := <-done
		if !ok || stream == nil {
			t.Fatal("handshake failed")
		}
		return stream
	}
	stream := punch("current")
	// Retry as if the original ACK went missing. Another ticket on the
	// same source port must never be routed into this stream.
	if _, ok := punchPeer(t.Context(), client, []string{server.LocalAddr().String()}, time.Second, "current"); !ok {
		t.Fatal("lost confirmation could not be recovered")
	}
	if _, ok := punchPeer(t.Context(), client, []string{server.LocalAddr().String()}, 70*time.Millisecond, "different"); ok {
		t.Fatal("answered unrelated probe on an active port")
	}
	m.expire(time.Now().Add(udpIdleTimeout))
	if _, err := stream.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("idle stream returned %v", err)
	}
	m.release(stream)
	// Legacy peers use the same binding after retirement.
	next := punch("")
	m.release(stream)
	m.mu.Lock()
	peers, probes := len(m.peers), len(m.probes)
	m.mu.Unlock()
	if peers != 1 || probes != 0 {
		t.Fatalf("after reuse: %d peers and %d probes", peers, probes)
	}
	m.release(next)
}
