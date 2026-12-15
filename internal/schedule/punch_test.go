package schedule

import (
	"net"
	"testing"
	"time"
)

func listenPunchSocket() (*net.UDPConn, error) {
	return net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
}

func TestLegacyPunchAfterEarlyProbe(t *testing.T) {
	client, err := listenPunchSocket()
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	workspace, err := listenPunchSocket()
	if err != nil {
		t.Fatal(err)
	}
	defer workspace.Close()
	// The workspace dispatcher had no waiter when the first probe arrived.
	// Queue its invitation so the client sees it before the next retry.
	if _, err := workspace.WriteToUDP([]byte(punchMagic), client.LocalAddr().(*net.UDPAddr)); err != nil {
		t.Fatal(err)
	}
	if _, ok := AttemptPunch(client, []string{workspace.LocalAddr().String()}, time.Second); !ok {
		t.Fatal("client missed invitation")
	}
	_ = workspace.SetReadDeadline(time.Now().Add(time.Second))
	var buf [64]byte
	for i := range 2 {
		n, _, err := workspace.ReadFrom(buf[:])
		if err != nil || string(buf[:n]) != punchMagic {
			t.Fatalf("probe %d: got %q, error %v", i+1, buf[:n], err)
		}
	}
}

func TestAttemptPunchCompletesBetweenReachableSockets(t *testing.T) {
	left, err := listenPunchSocket()
	if err != nil {
		t.Fatalf("ListenUDP() error = %v", err)
	}
	defer left.Close()
	right, err := listenPunchSocket()
	if err != nil {
		t.Fatalf("ListenUDP() error = %v", err)
	}
	defer right.Close()

	type result struct {
		addr net.Addr
		ok   bool
	}
	done := make(chan result, 1)
	go func() {
		addr, ok := AttemptPunch(left, []string{right.LocalAddr().String()}, 400*time.Millisecond)
		done <- result{addr: addr, ok: ok}
	}()
	rightAddr, rightOK := AttemptPunch(right, []string{left.LocalAddr().String()}, 400*time.Millisecond)
	leftResult := <-done
	if !leftResult.ok || !rightOK {
		t.Fatalf("punch left=%v right=%v, want both completed", leftResult.ok, rightOK)
	}
	if leftResult.addr == nil || rightAddr == nil {
		t.Fatal("punch completed without a peer address")
	}
}

func TestAttemptPunchFailsForDeadPeer(t *testing.T) {
	conn, err := listenPunchSocket()
	if err != nil {
		t.Fatalf("ListenUDP() error = %v", err)
	}
	defer conn.Close()
	addr, ok := AttemptPunch(conn, []string{"127.0.0.1:1"}, 120*time.Millisecond)
	if ok || addr != nil {
		t.Fatalf("punch to a dead peer = %v %v, want failure", addr, ok)
	}
}
