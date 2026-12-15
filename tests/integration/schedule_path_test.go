package integration

import (
	"bytes"
	"fmt"
	"testing"
)

func TestScheduledConcurrentUDPFileTransfers(t *testing.T) {
	srvAddr, tlsConfig := startTLSWorkspace(t)
	svc, schedAddr := startScheduler(t)
	registerWorkspace(t, schedAddr, "udp-files", srvAddr, []string{}, nil)
	ep := openClientEndpoint(t, schedAddr, "udp-files", nil, nil, svc)

	const clients = 4
	t.Run("sessions", func(t *testing.T) {
		for i := range clients {
			name := fmt.Sprintf("client-%d", i)
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				cli, _ := exchangeSession(t, ep.Addr, tlsConfig.Clone(), name)
				defer cli.Close()
				file, err := cli.Create(cli.RootNodeID, name+".bin", false)
				if err != nil {
					t.Fatal(err)
				}
				defer cli.CloseHandle(file.HandleID)
				// Exceed the per-stream receive limit and exercise a short tail.
				data := make([]byte, (512<<10)+i+1)
				for j := range data {
					data[j] = byte(j + j/997 + 23*i)
				}
				if _, err := cli.Write(file.HandleID, 0, data); err != nil {
					t.Fatal(err)
				}
				read, err := cli.Read(file.HandleID, 0, uint32(len(data)))
				if err != nil || !bytes.Equal(read.Data, data) {
					t.Fatalf("read %d bytes, want matching %d bytes: %v", len(read.Data), len(data), err)
				}
			})
		}
	})
	snapshot := svc.Snapshot()
	if len(snapshot.Sessions) != clients || snapshot.RelayBytes != 0 {
		t.Fatalf("got %d sessions and %d relay bytes", len(snapshot.Sessions), snapshot.RelayBytes)
	}
	for _, session := range snapshot.Sessions {
		if session.Via != "udp" {
			t.Fatalf("expected UDP, got %s", session.Via)
		}
	}
}

func TestDirectOrRelay(t *testing.T) {
	t.Run("tcp candidate", func(t *testing.T) {
		srvAddr, clientTLS := startTLSWorkspace(t)
		svc, schedAddr := startScheduler(t)
		registerWorkspace(t, schedAddr, "ws-tcp", srvAddr, nil, nil)
		endpoint := openClientEndpoint(t, schedAddr, "ws-tcp", nil, nil, svc)
		if endpoint.Path != "peer" {
			t.Fatalf("Path = %q, want peer", endpoint.Path)
		}
		cli, session := exchangeSession(t, endpoint.Addr, clientTLS, "peer-tcp")
		defer cli.Close()
		if session == 0 {
			t.Fatal("session id = 0")
		}
		if svc.RelayBytes() != 0 {
			t.Fatalf("RelayBytes = %d, want 0", svc.RelayBytes())
		}
		if svc.PeerBytes() == 0 {
			t.Fatal("PeerBytes = 0, want mount-protocol bytes on the peer path")
		}
	})

	t.Run("udp punch", func(t *testing.T) {
		srvAddr, clientTLS := startTLSWorkspace(t)
		svc, schedAddr := startScheduler(t)
		dead := []string{"127.0.0.1:1"}
		registerWorkspace(t, schedAddr, "ws-udp", srvAddr, dead, nil)
		endpoint := openClientEndpoint(t, schedAddr, "ws-udp", dead, nil, svc)
		if endpoint.Path != "peer" {
			t.Fatalf("Path = %q, want peer", endpoint.Path)
		}
		cli, session := exchangeSession(t, endpoint.Addr, clientTLS, "peer-udp")
		defer cli.Close()
		if session == 0 {
			t.Fatal("session id = 0")
		}
		if svc.RelayBytes() != 0 {
			t.Fatalf("RelayBytes = %d, want 0", svc.RelayBytes())
		}
		if svc.PeerBytes() == 0 {
			t.Fatal("PeerBytes = 0, want mount-protocol bytes on the punched path")
		}
	})

	t.Run("unreachable", func(t *testing.T) {
		srvAddr, clientTLS := startTLSWorkspace(t)
		svc, schedAddr := startScheduler(t)
		dead := []string{"127.0.0.1:1"}
		registerWorkspace(t, schedAddr, "ws-unreachable", srvAddr, dead, dead)
		endpoint := openClientEndpoint(t, schedAddr, "ws-unreachable", dead, dead, svc)
		if endpoint.Path != "relay" {
			t.Fatalf("Path = %q, want relay", endpoint.Path)
		}
		cli, session := exchangeSession(t, endpoint.Addr, clientTLS, "relay-fallback")
		defer cli.Close()
		if session == 0 {
			t.Fatal("session id = 0")
		}
		if svc.PeerBytes() != 0 {
			t.Fatalf("PeerBytes = %d, want 0", svc.PeerBytes())
		}
		if svc.RelayBytes() == 0 {
			t.Fatal("RelayBytes = 0, want the relay splice to count the mount payload")
		}
	})
}
