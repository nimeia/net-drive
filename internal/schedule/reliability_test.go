package schedule

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

// Delay only the response to the client. The workspace starts its punch
// immediately and the client can receive queued datagrams after it expired.
type delayedAttachListener struct {
	net.Listener
	delay time.Duration
}

func (l delayedAttachListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return delayedAttachConn{c, l.delay}, nil
}

type delayedAttachConn struct {
	net.Conn
	delay time.Duration
}

func (c delayedAttachConn) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte(`"op":"attach"`)) {
		time.Sleep(c.delay)
	}
	return c.Conn.Write(p)
}

func TestExpiredPunchFallsBackBeforeFirstByte(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	svc := NewService()
	go svc.Serve(delayedAttachListener{ln, 650 * time.Millisecond})
	addr := ln.Addr().String()
	registerWorkspace(t, addr, "late", startEcho(t), []string{}, nil)
	ep := dialWorkspace(t, addr, "late", nil, nil, svc)
	if ep.Path != "relay" {
		t.Fatalf("chose %q on a one-sided punch", ep.Path)
	}
	exchangePayload(t, ep.Addr, "late")
	if svc.RelayBytes() == 0 || svc.PeerBytes() != 0 {
		t.Fatal("expected an operational relay")
	}
}

func TestUnreachableBridgeRejectsAttach(t *testing.T) {
	for _, via := range []string{"udp", "relay"} {
		t.Run(via, func(t *testing.T) {
			svc, addr := startScheduleService(t)
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			bridge := ln.Addr().String()
			_ = ln.Close()
			var udp []string
			if via == "relay" {
				udp = []string{}
			}
			registerWorkspace(t, addr, "unavailable", bridge, []string{}, udp)
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			ep, err := OpenLocalEndpoint(ctx, JoinConfig{SchedAddr: addr, WorkspaceID: "unavailable", AdvertiseUDP: udp})
			if ep != nil {
				_ = ep.Close()
				t.Fatal("local endpoint returned before the bridge connected")
			}
			if err == nil || !strings.Contains(err.Error(), "bridge") || ctx.Err() != nil {
				t.Fatalf("expected a bridge error, got %v", err)
			}
			for _, session := range svc.Snapshot().Sessions {
				if session.Phase != "closed" {
					t.Fatalf("failed route still in phase %q", session.Phase)
				}
			}
		})
	}
}

func TestAttachCancellationInterruptsControlRead(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		ep, err := OpenLocalEndpoint(ctx, JoinConfig{SchedAddr: ln.Addr().String(), WorkspaceID: "cancel"})
		if ep != nil {
			_ = ep.Close()
		}
		done <- err
	}()
	c, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(make([]byte, 256)); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected cancellation, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("control read ignored cancellation")
	}
}

func TestMissingWorkspaceConfirmationExpiresWithoutEndpoint(t *testing.T) {
	svc, addr := startScheduleService(t)
	ctrl := dialTestScheduler(t, addr)
	defer ctrl.Close()
	if err := writeMsg(ctrl, message{Op: opRegister, WorkspaceID: "silent", Credential: "registration", Confirm: true}); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(ctrl)
	if registered, err := readMsg(reader); err != nil || !registered.Confirm {
		t.Fatalf("registration did not negotiate readiness: %v", err)
	}
	// The control connection stays open but the workspace never joins the route.
	ep, err := OpenLocalEndpoint(t.Context(), JoinConfig{SchedAddr: addr, WorkspaceID: "silent", AdvertiseUDP: []string{}})
	if ep != nil {
		_ = ep.Close()
		t.Fatal("unconfirmed relay returned a usable endpoint")
	}
	if err == nil || !strings.Contains(err.Error(), "readiness timeout") {
		t.Fatalf("expected bounded readiness failure, got %v", err)
	}
	snap := svc.Snapshot()
	if len(snap.Sessions) != 1 || snap.Sessions[0].Phase != "closed" {
		t.Fatal("pending relay was not retired")
	}
	rejectUsedTicket(t, addr, snap.Sessions[0].Ticket)
}

func TestConcurrentRelayDecisionsUseSeparateWaiters(t *testing.T) {
	svc, addr := startScheduleService(t)
	registerWorkspace(t, addr, "concurrent", startEcho(t), []string{}, []string{})
	t.Run("clients", func(t *testing.T) {
		for i := range 8 {
			name := string(rune('a' + i))
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				ep := dialWorkspace(t, addr, "concurrent", nil, []string{}, svc)
				exchangePayload(t, ep.Addr, name)
			})
		}
	})
	if svc.RelayBytes() != 16 {
		t.Fatalf("relay copied %d bytes, want 16", svc.RelayBytes())
	}
}
