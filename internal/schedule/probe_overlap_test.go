package schedule

import (
	"context"
	"net"
	"testing"
	"testing/synctest"
	"time"
)

func TestDirectProbeBudget(t *testing.T) {
	const ms = time.Millisecond
	for _, tc := range []struct {
		name                 string
		tcpWait, udpWait     time.Duration
		tcpOK, udpOK, cancel bool
		wantElapsed          time.Duration
	}{
		{name: "both time out", tcpWait: defaultProbeTimeout, udpWait: defaultPunchTimeout, wantElapsed: 420 * ms},
		{name: "late UDP reply", tcpWait: defaultProbeTimeout, udpWait: 260 * ms, udpOK: true, wantElapsed: 280 * ms},
		{name: "TCP rejected early", tcpWait: 3 * ms, udpWait: 8 * ms, udpOK: true, wantElapsed: 11 * ms},
		{name: "fast TCP skips UDP", tcpWait: 3 * ms, udpWait: defaultPunchTimeout, tcpOK: true, wantElapsed: 3 * ms},
		{name: "TCP cancels pending UDP", tcpWait: 90 * ms, udpWait: defaultPunchTimeout, tcpOK: true, wantElapsed: 90 * ms},
		{name: "caller cancels both", tcpWait: 55 * ms, udpWait: defaultPunchTimeout, cancel: true, wantElapsed: 55 * ms},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				left, right := net.Pipe()
				defer left.Close()
				defer right.Close()
				var started, finished bool
				tcp := func() ([]string, net.Conn) {
					time.Sleep(tc.tcpWait)
					if tc.tcpOK {
						return []string{"tcp"}, left
					}
					if tc.cancel {
						cancel()
					}
					return nil, nil
				}
				udp := func(ctx context.Context) net.Addr {
					started = true
					defer func() { finished = true }()
					select {
					case <-ctx.Done():
					case <-time.After(tc.udpWait):
						if tc.udpOK {
							return &net.UDPAddr{}
						}
					}
					return nil
				}
				addrs, conn, peer := probeBoth(ctx, tcp, udp)
				elapsed := time.Since(start)
				t.Logf("probes completed in %v", elapsed)
				if elapsed != tc.wantElapsed {
					t.Fatalf("elapsed %v, want %v", elapsed, tc.wantElapsed)
				}
				if tc.tcpOK != (conn != nil) || tc.tcpOK != (len(addrs) == 1) || tc.udpOK != (peer != nil) {
					t.Fatalf("TCP %v, UDP %v", conn, peer)
				}
				if started != finished || started != (!tc.tcpOK || tc.tcpWait > tcpHeadStart) {
					t.Fatalf("UDP probe started=%t, finished=%t", started, finished)
				}
			})
		})
	}
}

func TestTCPWinReleasesEarlyUDPPeer(t *testing.T) {
	server, err := listenPunchSocket()
	if err != nil {
		t.Fatal(err)
	}
	mux := newWorkspaceUDP(server)
	defer mux.close()
	client, err := listenPunchSocket()
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	echo := startEcho(t)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	side := &workspaceSide{
		ctx: ctx, cfg: JoinConfig{PunchTimeout: 2 * time.Second}, udp: mux,
		waiters: make(map[string]*peerWaiter),
	}
	msg := message{Op: opPeer, Ticket: "overlap", Confirm: true, UDP: []string{client.LocalAddr().String()}}
	waiter := side.registerWait(msg.Ticket)
	done := make(chan struct{})
	go func() {
		defer close(done)
		side.handlePeer(msg, waiter)
	}()

	// Delay the successful TCP dial until the workspace has acknowledged
	// the probe and allocated a stream on its shared socket.
	confirmed := make(chan net.Addr, 1)
	tcp := func() ([]string, net.Conn) {
		select {
		case peer := <-confirmed:
			if peer == nil {
				return nil, nil
			}
		case <-ctx.Done():
			return nil, nil
		}
		return probeTCP(ctx, []string{echo}, time.Second)
	}
	udp := func(ctx context.Context) net.Addr {
		addr, _ := punchPeer(ctx, client, []string{server.LocalAddr().String()}, 2*time.Second, msg.Ticket)
		confirmed <- addr
		return addr
	}
	addrs, conn, peer := probeBoth(ctx, tcp, udp)
	if conn == nil {
		t.Fatal("expected TCP after the UDP handshake")
	}
	defer conn.Close()
	if len(addrs) != 1 || addrs[0] != echo || peer != nil {
		t.Fatalf("unexpected result: TCP %v, UDP %v", addrs, peer)
	}
	side.deliver(message{Op: opDecide, Via: "tcp", Ticket: msg.Ticket})
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("workspace did not finish the discarded UDP handshake")
	}
	mux.mu.Lock()
	defer mux.mu.Unlock()
	if len(mux.peers) != 0 || len(mux.probes) != 0 || len(side.waiters) != 0 {
		t.Fatal("discarded UDP probe retained workspace state")
	}
}
