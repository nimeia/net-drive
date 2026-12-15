package schedule

import (
	"net"
	"slices"
	"testing"
	"time"
)

func TestObservationUsesSourcePortAndRetainsLAN(t *testing.T) {
	d := listenDiscovery(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if d == nil {
		t.Fatal("could not start UDP discovery")
	}
	defer d.conn.Close()
	sock, err := listenPunchSocket()
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()
	lan := []string{"192.0.2.21:10101"}
	got := d.observe(func(m message) error {
		if m.Op != opDiscover || m.Nonce == "" {
			t.Fatal("missing discovery challenge")
		}
		_, err := sock.WriteTo([]byte(discoveryPrefix+m.Nonce), d.conn.LocalAddr())
		return err
	}, lan)
	if !slices.Equal(got, []string{sock.LocalAddr().String(), lan[0]}) {
		t.Fatalf("observed candidates %v", got)
	}
	got = d.observe(func(message) error { return nil }, lan)
	if !slices.Equal(got, lan) {
		t.Fatalf("lost LAN candidate when discovery was unavailable: %v", got)
	}
	d.pending.Range(func(_, _ any) bool { t.Error("observation retained after completion"); return false })
}

func TestNonLoopbackSchedulerSupportsUDPWithLocalBridge(t *testing.T) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	var ln net.Listener
	for _, addr := range addrs {
		ip, ok := addr.(*net.IPNet)
		if !ok || ip.IP.To4() == nil || !ip.IP.IsPrivate() {
			continue
		}
		ln, err = net.Listen("tcp4", net.JoinHostPort(ip.IP.String(), "0"))
		if err == nil {
			break
		}
	}
	if ln == nil {
		t.Skip("no private IPv4 interface available for a non-loopback connection")
	}
	defer ln.Close()
	svc := NewService()
	go svc.Serve(ln)
	addr := ln.Addr().String()
	registerWorkspace(t, addr, "local-bridge", startEcho(t), nil, nil)
	ep := dialWorkspace(t, addr, "local-bridge", nil, nil, svc)
	exchangePayload(t, ep.Addr, "local-bridge")
	snap := svc.Snapshot()
	if len(snap.Sessions) != 1 || snap.Sessions[0].Via != "udp" || svc.RelayBytes() != 0 || svc.PeerBytes() == 0 {
		t.Fatalf("expected actual UDP traffic over a non-loopback interface, sessions=%v", snap.Sessions)
	}
}

func TestUDPDiscoveryUnavailableStillAllowsTCPAndRelay(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	busy, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: ln.Addr().(*net.TCPAddr).Port})
	if err != nil {
		t.Skip("matching UDP port already in use")
	}
	defer busy.Close()
	svc := NewService()
	go svc.Serve(ln)
	a := ln.Addr().String()
	for _, tc := range []struct {
		id   string
		tcp  []string
		path string
	}{
		{"direct", nil, "peer"}, {"relay", []string{}, "relay"},
	} {
		registerWorkspace(t, a, tc.id, startEcho(t), tc.tcp, []string{})
		ep := dialWorkspace(t, a, tc.id, nil, []string{}, svc)
		if ep.Path != tc.path {
			t.Fatalf("path=%s want %s", ep.Path, tc.path)
		}
		exchangePayload(t, ep.Addr, tc.id)
	}
}

func TestPunchRequiresCurrentReply(t *testing.T) {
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
	for _, p := range [][]byte{[]byte(punchMagic), punchPacket("old", "ack"), punchPacket("current", "invite")} {
		if _, err := right.WriteTo(p, left.LocalAddr()); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := punchPeer(t.Context(), left, []string{right.LocalAddr().String()}, 60*time.Millisecond, "current"); ok {
		t.Fatal("stale or one-way message established a direct route")
	}
}
