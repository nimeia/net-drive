package schedule

import (
	"net"
	"testing"
	"time"
)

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
