package schedule

import (
	"bufio"
	"context"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"
)

func TestCancelPartialControlRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		client, server := net.Pipe()
		defer client.Close()
		done := make(chan struct{})
		go func() {
			NewService().handle(ctx, server, nil)
			close(done)
		}()
		if _, err := client.Write([]byte(`{"op":`)); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		cancel()
		<-done
		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("cancel waited %v for control deadline", elapsed)
		}
	})
}

func TestListenerShutdownInterruptsDiscovery(t *testing.T) {
	d := listenDiscovery(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if d == nil {
		t.Fatal("could not listen for discovery")
	}
	defer d.conn.Close()
	start := time.Now()
	lan := []string{"127.0.0.1:10000"}
	got := d.observe(func(message) error {
		_ = d.conn.Close()
		return nil
	}, lan)
	if time.Since(start) >= discoveryTimeout || len(got) != 1 || got[0] != lan[0] {
		t.Fatalf("discovery did not promptly return the original candidate: %v", got)
	}
}

// Keep the two relay roles under test control so either can leave before
// their counterpart arrives. No bridge or retry loop is involved.
func schedulerRequest(t *testing.T, addr string, msg message) (net.Conn, message) {
	t.Helper()
	conn := dialTestScheduler(t, addr)
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if err := writeMsg(conn, msg); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	resp, err := readMsg(reader)
	if err != nil || !resp.OK || resp.Op != msg.Op {
		t.Fatalf("%s response %+v, err=%v", msg.Op, resp, err)
	}
	return prefixConn{Conn: conn, reader: reader}, resp
}

func pendingRelayTicket(t *testing.T, addr, id string) string {
	t.Helper()
	_, attach := schedulerRequest(t, addr, message{Op: opAttach, WorkspaceID: id})
	schedulerRequest(t, addr, message{Op: opDecide, Ticket: attach.Ticket, Path: "relay", Via: "relay"})
	return attach.Ticket
}

func TestPendingRelayReleasedOnDisconnect(t *testing.T) {
	for _, reason := range []string{"relay", "registration", "replacement", "shutdown"} {
		t.Run(reason, func(t *testing.T) {
			svc, ln := limitedService(t, RelayLimits{MaxSessions: 1, MaxPerWorkspace: 1})
			addr := ln.Addr().String()
			reg := message{Op: opRegister, WorkspaceID: "pending", Credential: "registration"}
			control, _ := schedulerRequest(t, addr, reg)
			ticket := pendingRelayTicket(t, addr, reg.WorkspaceID)
			side, _ := schedulerRequest(t, addr, message{Op: opRedeem, Ticket: ticket, Role: "workspace"})
			waitForSlots(t, svc, 1)
			switch reason {
			case "relay":
				_ = side.Close()
			case "registration":
				_ = control.Close()
			case "replacement":
				schedulerRequest(t, addr, reg)
			case "shutdown":
				_ = ln.Close()
			}
			waitForSlots(t, svc, 0)
			if reason != "relay" {
				if n, err := side.Read(make([]byte, 1)); n != 0 || err == nil {
					t.Fatal("orphan relay still open")
				} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
					t.Fatal("timed out waiting for orphan relay to close")
				}
			}
			if err := svc.registry.Consume(ticket); err != errTicketUsed {
				t.Fatal("orphan ticket remained valid")
			}
			if reason == "relay" || reason == "replacement" {
				pendingRelayTicket(t, addr, reg.WorkspaceID)
			}
		})
	}
}

func TestRegistrationReplacementKeepsPairedRelay(t *testing.T) {
	svc, ln := limitedService(t, RelayLimits{MaxSessions: 2})
	addr := ln.Addr().String()
	reg := message{Op: opRegister, WorkspaceID: "paired", Credential: "registration"}
	schedulerRequest(t, addr, reg)
	ticket := pendingRelayTicket(t, addr, reg.WorkspaceID)
	client, _ := schedulerRequest(t, addr, message{Op: opRedeem, Ticket: ticket, Role: "client"})
	if _, err := client.Write([]byte("early")); err != nil {
		t.Fatal(err)
	}
	workspace, _ := schedulerRequest(t, addr, message{Op: opRedeem, Ticket: ticket, Role: "workspace"})
	for range 8 {
		pendingRelayTicket(t, addr, reg.WorkspaceID)
		schedulerRequest(t, addr, reg)
		if got := svc.relays.snapshot().InUse; got != 1 {
			t.Fatalf("replacement acknowledged with %d slots still in use", got)
		}
	}
	if _, err := client.Write([]byte("late")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len("earlylate"))
	if _, err := io.ReadFull(workspace, buf); err != nil || string(buf) != "earlylate" {
		t.Fatalf("paired relay returned %q, err=%v", buf, err)
	}
	waitForSlots(t, svc, 1)
	_ = client.Close()
	waitForSlots(t, svc, 0)
}

func TestFailedRedeemReplyReleasesSlot(t *testing.T) {
	svc, ln := limitedService(t, RelayLimits{MaxSessions: 1})
	addr := ln.Addr().String()
	reg := message{Op: opRegister, WorkspaceID: "failed", Credential: "registration"}
	schedulerRequest(t, addr, reg)
	for _, role := range []string{"workspace", "client"} {
		ticket := pendingRelayTicket(t, addr, reg.WorkspaceID)
		if role == "client" {
			schedulerRequest(t, addr, message{Op: opRedeem, Ticket: ticket, Role: "workspace"})
		}
		// Force a failed acknowledgement on either the first or second leg.
		local, remote := net.Pipe()
		_ = remote.Close()
		req := message{Op: opRedeem, Ticket: ticket, Role: role}
		accepted := svc.redeem(t.Context(), local, bufio.NewReader(local), req)
		_ = local.Close()
		if accepted || svc.relays.snapshot().InUse != 0 || svc.registry.Consume(ticket) != errTicketUsed {
			t.Fatalf("failed %s reply left a reservation or ticket", role)
		}
	}
}

func TestPendingRelayDisconnectWakesDecision(t *testing.T) {
	svc, ln := limitedService(t, RelayLimits{MaxSessions: 1})
	addr := ln.Addr().String()
	reg := message{Op: opRegister, WorkspaceID: "waiting", Credential: "registration", Confirm: true}
	ctrl, _ := schedulerRequest(t, addr, reg)
	_, attach := schedulerRequest(t, addr, message{Op: opAttach, WorkspaceID: reg.WorkspaceID, Confirm: true})
	decision := dialTestScheduler(t, addr)
	defer decision.Close()
	if err := writeMsg(decision, message{Op: opDecide, Ticket: attach.Ticket, Path: "relay", Via: "relay"}); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(ctrl)
	for _, op := range []string{opPeer, opDecide} {
		if msg, err := readMsg(reader); err != nil || msg.Op != op {
			t.Fatalf("expected %s, got %+v, err=%v", op, msg, err)
		}
	}
	side, _ := schedulerRequest(t, addr, message{Op: opRedeem, Ticket: attach.Ticket, Role: "workspace"})
	_ = side.Close()
	_ = decision.SetReadDeadline(time.Now().Add(readyTimeout / 2))
	if resp, err := readMsg(bufio.NewReader(decision)); err != nil || resp.OK || resp.Error == "" {
		t.Fatalf("expected early rejection, got %+v, err=%v", resp, err)
	}
	waitForSlots(t, svc, 0)
}

func TestListenerShutdownDrainsSessionsBeforeReturn(t *testing.T) {
	svc := NewService()
	for range 3 {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		done := make(chan error, 1)
		go func() { done <- svc.Serve(ln) }()
		addr := ln.Addr().String()
		reg := message{Op: opRegister, WorkspaceID: "restart", Credential: "registration"}
		schedulerRequest(t, addr, reg)
		schedulerRequest(t, addr, message{Op: opAttach, WorkspaceID: reg.WorkspaceID})
		waiting := pendingRelayTicket(t, addr, reg.WorkspaceID)
		schedulerRequest(t, addr, message{Op: opRedeem, Ticket: waiting, Role: "client"})
		active := pendingRelayTicket(t, addr, reg.WorkspaceID)
		schedulerRequest(t, addr, message{Op: opRedeem, Ticket: active, Role: "workspace"})
		schedulerRequest(t, addr, message{Op: opRedeem, Ticket: active, Role: "client"})
		_ = ln.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			t.Fatal("listener close did not drain outstanding requests")
		}
		snap := svc.Snapshot()
		if len(snap.Workspaces) != 0 || snap.Relay.InUse != 0 {
			t.Fatalf("leftover registrations or relays: %+v", snap)
		}
		for _, session := range snap.Sessions {
			if session.Phase != "closed" || svc.registry.Consume(session.Ticket) != errTicketUsed {
				t.Fatalf("unfinished session %+v", session)
			}
		}
	}
}
