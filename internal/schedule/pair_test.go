package schedule

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestShippedPathsUsePeerOrRelay(t *testing.T) {
	t.Run("tcp candidate", func(t *testing.T) {
		svc, sched := startScheduleService(t)
		echo := startEcho(t)
		registerWorkspace(t, sched, "ws-tcp", echo, nil, nil)
		client := dialWorkspace(t, sched, "ws-tcp", nil, nil, svc)
		if client.Path != "peer" {
			t.Fatalf("Path = %q, want peer", client.Path)
		}
		exchangePayload(t, client.Addr, "tcp-candidate")
		exchangePayload(t, client.Addr, "tcp-reconnect")
		if svc.RelayBytes() != 0 {
			t.Fatalf("RelayBytes = %d, want 0", svc.RelayBytes())
		}
		if svc.PeerBytes() == 0 {
			t.Fatal("PeerBytes = 0, want the mount payload on the peer path")
		}
	})

	t.Run("udp punch", func(t *testing.T) {
		svc, sched := startScheduleService(t)
		echo := startEcho(t)
		dead := []string{"127.0.0.1:1"}
		registerWorkspace(t, sched, "ws-udp", echo, dead, nil)
		client := dialWorkspace(t, sched, "ws-udp", dead, nil, svc)
		if client.Path != "peer" {
			t.Fatalf("Path = %q, want peer", client.Path)
		}
		exchangePayload(t, client.Addr, "udp-punch")
		if svc.RelayBytes() != 0 {
			t.Fatalf("RelayBytes = %d, want 0", svc.RelayBytes())
		}
		if svc.PeerBytes() == 0 {
			t.Fatal("PeerBytes = 0, want the mount payload on the punched path")
		}
		exchangePayload(t, client.Addr, "udp-reconnect")
	})

	t.Run("unreachable", func(t *testing.T) {
		svc, sched := startScheduleService(t)
		echo := startEcho(t)
		dead := []string{"127.0.0.1:1"}
		registerWorkspace(t, sched, "ws-relay", echo, dead, dead)
		first := dialWorkspace(t, sched, "ws-relay", dead, dead, svc)
		if first.Path != "relay" {
			t.Fatalf("Path = %q, want relay", first.Path)
		}
		second := dialWorkspace(t, sched, "ws-relay", dead, dead, svc)
		if second.Path != "relay" {
			t.Fatalf("second Path = %q, want relay", second.Path)
		}
		exchangePayload(t, first.Addr, "relay-one")
		exchangePayload(t, first.Addr, "relay-reconnect")
		exchangePayload(t, second.Addr, "relay-two")
		if svc.PeerBytes() != 0 {
			t.Fatalf("PeerBytes = %d, want 0", svc.PeerBytes())
		}
		if svc.RelayBytes() == 0 {
			t.Fatal("RelayBytes = 0, want the relay splice to count the payload")
		}
		rejectUsedTicket(t, sched, first.Ticket)
		rejectUsedTicket(t, sched, second.Ticket)
	})
}

func startScheduleService(t *testing.T) (*Service, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	svc := NewService()
	go func() { _ = svc.Serve(ln) }()
	return svc, ln.Addr().String()
}

func startEcho(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(conn)
		}
	}()
	return ln.Addr().String()
}

func registerWorkspace(t *testing.T, sched, id, bridge string, tcp, udp []string) {
	t.Helper()
	endpoint, err := ServeWorkspace(context.Background(), JoinConfig{
		SchedAddr:    sched,
		WorkspaceID:  id,
		Credential:   "relay-registration-credential",
		BridgeAddr:   bridge,
		AdvertiseTCP: tcp,
		AdvertiseUDP: udp,
	})
	if err != nil {
		t.Fatalf("ServeWorkspace() error = %v", err)
	}
	t.Cleanup(func() { _ = endpoint.Close() })
}

func dialWorkspace(t *testing.T, sched, id string, tcp, udp []string, meter *Service) *Endpoint {
	t.Helper()
	endpoint, err := OpenLocalEndpoint(context.Background(), JoinConfig{
		SchedAddr:    sched,
		WorkspaceID:  id,
		AdvertiseTCP: tcp,
		AdvertiseUDP: udp,
		Meter:        meter,
	})
	if err != nil {
		t.Fatalf("OpenLocalEndpoint() error = %v", err)
	}
	t.Cleanup(func() { _ = endpoint.Close() })
	if _, _, err := net.SplitHostPort(endpoint.Addr); err != nil {
		t.Fatalf("local endpoint %q is not host:port: %v", endpoint.Addr, err)
	}
	return endpoint
}

func exchangePayload(t *testing.T, addr, payload string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		t.Fatalf("Dial(%s) error = %v", addr, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte(payload)); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	buf := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("ReadFull() error = %v", err)
	}
	if !bytes.Equal(buf, []byte(payload)) {
		t.Fatalf("payload = %q, want %q", buf, payload)
	}
}

func rejectUsedTicket(t *testing.T, sched, ticket string) {
	t.Helper()
	conn, err := net.Dial("tcp", sched)
	if err != nil {
		t.Fatalf("Dial() error = %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if err := writeMsg(conn, message{Op: opRedeem, Ticket: ticket, Role: "client"}); err != nil {
		t.Fatalf("redeem write error = %v", err)
	}
	resp, err := readMsg(bufio.NewReader(conn))
	if err != nil {
		t.Fatalf("redeem read error = %v", err)
	}
	if resp.OK || !strings.Contains(resp.Error, "ticket used") {
		raw, _ := json.Marshal(resp)
		t.Fatalf("second redeem = %s, want ticket used", raw)
	}
}
